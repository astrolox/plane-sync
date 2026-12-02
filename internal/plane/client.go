// Package plane is a small client for the Plane REST API.
package plane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultAPIBase is Plane Cloud.
const DefaultAPIBase = "https://api.plane.so/api/v1"

const maxAttempts = 5

// RequestsPerMinute is Plane's rate limit per API key.
const RequestsPerMinute = 60

// waitNotice is how often a request still unanswered is reported, so that a
// slow one does not look like a hang.
var waitNotice = 30 * time.Second

// Client calls the API for one workspace, pacing itself to the rate limit.
type Client struct {
	base      string
	workspace string
	key       string
	http      *http.Client
	notBefore time.Time // when the next request may be sent
}

// New returns a client.
func New(apiBase, workspace, key string) *Client {
	return &Client{
		base:      strings.TrimRight(apiBase, "/"),
		workspace: workspace,
		key:       key,
		http:      &http.Client{Timeout: 180 * time.Second},
	}
}

// Error is a non-2xx response.
type Error struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Status, e.Body)
}

// IsNotFound reports whether err is a 404.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if d > 3*time.Second {
		slog.Info("waiting for the API rate limit", "seconds", int(d.Seconds()+0.5))
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// resetWait is how long until the rate limit window resets.
func resetWait(h http.Header) time.Duration {
	now := time.Now()
	if t, err := http.ParseTime(h.Get("Date")); err == nil {
		now = t // compare server times, not our clock
	}
	wait := 61 * time.Second
	if s := h.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			wait = time.Duration(n) * time.Second
		}
	} else if n, err := strconv.ParseInt(h.Get("X-Ratelimit-Reset"), 10, 64); err == nil {
		wait = time.Unix(n, 0).Sub(now) + time.Second
	}
	return min(max(wait, time.Second), 65*time.Second)
}

// roundTrip sends req and reads the whole response, reporting while it waits.
func (c *Client) roundTrip(req *http.Request, what string) (resp *http.Response, data []byte, readErr, err error) {
	done := make(chan struct{})
	var reporting sync.WaitGroup
	reporting.Add(1)
	go func(start time.Time) {
		defer reporting.Done()
		tick := time.NewTicker(waitNotice)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				slog.Info("still waiting for Plane", "request", uuidPattern.ReplaceAllString(what, "…"),
					"waited", time.Since(start).Round(time.Second))
			}
		}
	}(time.Now())
	defer func() {
		close(done)
		reporting.Wait()
	}()
	if resp, err = c.http.Do(req); err != nil {
		return nil, nil, nil, err
	}
	data, readErr = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, data, readErr, nil
}

var uuidPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// do sends one request. path is relative to the workspace. It returns the
// server's time of the response (its Date header).
func (c *Client) do(ctx context.Context, method, path string, in, out any) (time.Time, error) {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return time.Time{}, err
		}
	}
	target := c.base + "/workspaces/" + url.PathEscape(c.workspace) + "/" + path
	for attempt := 1; ; attempt++ {
		if err := sleep(ctx, time.Until(c.notBefore)); err != nil {
			return time.Time{}, err
		}
		// A write that has been started is allowed to finish, so that an
		// interrupt does not leave us unsure whether it happened.
		reqCtx := ctx
		if method != http.MethodGet {
			reqCtx = context.WithoutCancel(ctx)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, target, bytes.NewReader(body))
		if err != nil {
			return time.Time{}, err
		}
		req.Header.Set("X-API-Key", c.key)
		req.Header.Set("User-Agent", "plane-sync")
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, data, readErr, err := c.roundTrip(req, method+" "+path)
		if err != nil {
			if method == http.MethodGet && attempt < maxAttempts && ctx.Err() == nil {
				slog.Warn("request failed, retrying", "path", path, "error", err)
				if err := sleep(ctx, time.Duration(attempt)*2*time.Second); err != nil {
					return time.Time{}, err
				}
				continue
			}
			return time.Time{}, fmt.Errorf("%s %s: %w", method, path, err)
		}

		if n, err := strconv.Atoi(resp.Header.Get("X-Ratelimit-Remaining")); err == nil && n <= 0 {
			c.notBefore = time.Now().Add(resetWait(resp.Header))
		}
		// A 429 was not acted on, so even writes are safe to retry.
		if resp.StatusCode == http.StatusTooManyRequests && attempt < maxAttempts {
			c.notBefore = time.Now().Add(resetWait(resp.Header))
			continue
		}
		if resp.StatusCode >= 500 && method == http.MethodGet && attempt < maxAttempts {
			if err := sleep(ctx, time.Duration(attempt)*2*time.Second); err != nil {
				return time.Time{}, err
			}
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			msg := strings.TrimSpace(string(data))
			if len(msg) > 300 {
				msg = msg[:300] + "..."
			}
			return time.Time{}, &Error{method, path, resp.StatusCode, msg}
		}
		if readErr != nil {
			return time.Time{}, fmt.Errorf("%s %s: reading response: %w", method, path, readErr)
		}
		date, err := http.ParseTime(resp.Header.Get("Date"))
		if err != nil {
			date = time.Now()
		}
		if out != nil && len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return date, fmt.Errorf("%s %s: decoding response: %w", method, path, err)
			}
		}
		return date.UTC(), nil
	}
}

// list reads every page of a list endpoint. Some endpoints return a bare
// array instead of a page.
func list[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	if query == nil {
		query = url.Values{}
	}
	query.Set("per_page", "1000")
	var all []T
	for {
		var raw json.RawMessage
		if _, err := c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &raw); err != nil {
			return nil, err
		}
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
			if err := json.Unmarshal(t, &all); err != nil {
				return nil, fmt.Errorf("GET %s: %w", path, err)
			}
			return all, nil
		}
		var page struct {
			Results []T    `json:"results"`
			Next    string `json:"next_cursor"`
			More    bool   `json:"next_page_results"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("GET %s: %w", path, err)
		}
		if page.Results == nil {
			return nil, fmt.Errorf("GET %s: unexpected response without results", path)
		}
		all = append(all, page.Results...)
		if !page.More || page.Next == "" {
			return all, nil
		}
		query.Set("cursor", page.Next)
	}
}
