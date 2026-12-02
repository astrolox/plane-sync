package plane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(srv.URL+"/api/v1/", "my ws", "secret-key")
}

func TestNewTrimsBase(t *testing.T) {
	c := New("https://example.com/api/v1///", "w", "k")
	if c.base != "https://example.com/api/v1" {
		t.Errorf("base = %q", c.base)
	}
}

func TestRequestShape(t *testing.T) {
	var got *http.Request
	var body []byte
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		body = make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		w.Header().Set("Date", "Mon, 02 Jan 2006 15:04:05 GMT")
		_, _ = w.Write([]byte(`{"id":"x"}`))
	})
	var out struct{ ID string }
	when, err := c.do(context.Background(), http.MethodPatch, "projects/p/work-items/i/", map[string]any{"a": 1}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPatch {
		t.Errorf("method = %s", got.Method)
	}
	if got.URL.EscapedPath() != "/api/v1/workspaces/my%20ws/projects/p/work-items/i/" {
		t.Errorf("path = %s", got.URL.EscapedPath())
	}
	if got.Header.Get("X-API-Key") != "secret-key" {
		t.Errorf("X-API-Key = %q", got.Header.Get("X-API-Key"))
	}
	if got.Header.Get("Content-Type") != "application/json" || got.Header.Get("Accept") != "application/json" {
		t.Errorf("headers = %v", got.Header)
	}
	if got.Header.Get("User-Agent") != "plane-sync" {
		t.Errorf("User-Agent = %q", got.Header.Get("User-Agent"))
	}
	if string(body) != `{"a":1}` {
		t.Errorf("body = %s", body)
	}
	if out.ID != "x" {
		t.Errorf("out = %+v", out)
	}
	if want := time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC); !when.Equal(want) {
		t.Errorf("server time = %v, want %v", when, want)
	}
}

func TestGetSendsNoContentType(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "" {
			t.Errorf("Content-Type = %q on a GET", ct)
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.do(context.Background(), http.MethodGet, "x/", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestErrorResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`  {"error":"nope"}  `))
	})
	_, err := c.do(context.Background(), http.MethodGet, "projects/x/", nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = false", err)
	}
	e, ok := err.(*Error)
	if !ok {
		t.Fatalf("err is %T", err)
	}
	if e.Status != 404 || e.Body != `{"error":"nope"}` || e.Method != "GET" || e.Path != "projects/x/" {
		t.Errorf("error = %+v", e)
	}
	if !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("message = %q", err)
	}
	if IsNotFound(fmt.Errorf("plain")) || IsNotFound(nil) {
		t.Error("IsNotFound true for a non-404")
	}
}

func TestErrorBodyIsTruncated(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(strings.Repeat("x", 1000)))
	})
	_, err := c.do(context.Background(), http.MethodPost, "x/", map[string]any{}, nil)
	e := err.(*Error)
	if len(e.Body) != 303 || !strings.HasSuffix(e.Body, "...") {
		t.Errorf("body length %d", len(e.Body))
	}
}

func TestBadJSONResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`<html>`)) })
	var out map[string]any
	_, err := c.do(context.Background(), http.MethodGet, "x/", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "decoding response") {
		t.Errorf("err = %v", err)
	}
}

func TestEmptyResponseBody(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	var out map[string]any
	if _, err := c.do(context.Background(), http.MethodDelete, "x/", nil, &out); err != nil {
		t.Fatal(err)
	}
}

func TestRetriesOn429EvenForWrites(t *testing.T) {
	var n atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	start := time.Now()
	if _, err := c.do(context.Background(), http.MethodPost, "x/", map[string]any{"a": 1}, nil); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Errorf("requests = %d, want 2", n.Load())
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Errorf("did not wait for Retry-After: %v", time.Since(start))
	}
}

func TestRetriesGetOn5xx(t *testing.T) {
	if testing.Short() {
		t.Skip("waits 2s")
	}
	var n atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.do(context.Background(), http.MethodGet, "x/", nil, nil); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 {
		t.Errorf("requests = %d, want 2", n.Load())
	}
}

func TestDoesNotRetryWriteOn5xx(t *testing.T) {
	var n atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := c.do(context.Background(), http.MethodPost, "x/", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if n.Load() != 1 {
		t.Errorf("a write was sent %d times", n.Load())
	}
}

func TestCancelledContext(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.do(ctx, http.MethodGet, "x/", nil, nil); err == nil {
		t.Fatal("expected an error")
	}
}

func TestRateLimitExhaustedDelaysNextRequest(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ratelimit-Remaining", "0")
		w.Header().Set("Retry-After", "1")
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.do(context.Background(), http.MethodGet, "x/", nil, nil); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(c.notBefore); d < 500*time.Millisecond || d > 2*time.Second {
		t.Errorf("next request delayed by %v, want about 1s", d)
	}
}

func TestResetWait(t *testing.T) {
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		h    http.Header
		want time.Duration
	}{
		{"nothing known", h(), 61 * time.Second},
		{"retry after", h("Retry-After", "7"), 7 * time.Second},
		{"retry after capped", h("Retry-After", "3600"), 65 * time.Second},
		{"retry after zero is at least a second", h("Retry-After", "0"), time.Second},
		{"retry after garbage", h("Retry-After", "soon"), 61 * time.Second},
		{"reset uses server date", h("Date", now.Format(http.TimeFormat), "X-Ratelimit-Reset", fmt.Sprint(now.Add(20*time.Second).Unix())), 21 * time.Second},
		{"reset in the past", h("Date", now.Format(http.TimeFormat), "X-Ratelimit-Reset", fmt.Sprint(now.Add(-time.Hour).Unix())), time.Second},
	}
	for _, c := range cases {
		if got := resetWait(c.h); got != c.want {
			t.Errorf("%s: resetWait = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestListPagination(t *testing.T) {
	var queries []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"results":[{"id":"1","name":"a"},{"id":"2","name":"b"}],"next_cursor":"c2","next_page_results":true}`))
		case "c2":
			_, _ = w.Write([]byte(`{"results":[{"id":"3","name":"c"}],"next_cursor":"c3","next_page_results":false}`))
		default:
			t.Errorf("unexpected cursor %q", r.URL.Query().Get("cursor"))
		}
	})
	got, err := c.States(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "a" || got[2].ID != "3" {
		t.Errorf("got %+v", got)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "per_page=1000") || !strings.Contains(queries[1], "cursor=c2") {
		t.Errorf("queries = %v", queries)
	}
}

func TestListBareArray(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"1","display_name":"jane"}]`))
	})
	got, err := c.Members(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].DisplayName != "jane" {
		t.Errorf("got %+v", got)
	}
}

func TestListWithoutResults(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"detail":"x"}`)) })
	if _, err := c.Labels(context.Background(), "proj"); err == nil || !strings.Contains(err.Error(), "without results") {
		t.Errorf("err = %v", err)
	}
}

func TestListEmptyResults(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"results":[]}`)) })
	got, err := c.Modules(context.Background(), "proj")
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestListPaths(t *testing.T) {
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+"?"+r.URL.Query().Get("fields"))
		if strings.HasSuffix(r.URL.Path, "/relations/") {
			_, _ = w.Write([]byte(`{"blocked_by":["u1"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[]}`))
	})
	ctx := context.Background()
	_, _ = c.Projects(ctx)
	_, _ = c.Stamps(ctx, "P")
	_, _ = c.WorkItems(ctx, "P")
	_, _ = c.ModuleItems(ctx, "P", "M")
	_, _ = c.Comments(ctx, "P", "I")
	rel, err := c.Relations(ctx, "P", "I")
	if err != nil || len(rel["blocked_by"]) != 1 || rel["blocked_by"][0] != "u1" {
		t.Errorf("relations = %v, %v", rel, err)
	}
	want := []string{
		"/api/v1/workspaces/my ws/projects/?",
		"/api/v1/workspaces/my ws/projects/P/work-items/?id,sequence_id,last_activity_at,updated_at,archived_at",
		"/api/v1/workspaces/my ws/projects/P/work-items/?",
		"/api/v1/workspaces/my ws/projects/P/modules/M/module-issues/?",
		"/api/v1/workspaces/my ws/projects/P/work-items/I/comments/?",
		"/api/v1/workspaces/my ws/projects/P/work-items/I/relations/?",
	}
	if strings.Join(paths, "\n") != strings.Join(want, "\n") {
		t.Errorf("paths:\n%s\nwant:\n%s", strings.Join(paths, "\n"), strings.Join(want, "\n"))
	}
}

func TestWorkItemByIdentifierEscapes(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.EscapedPath(), "/work-items/A%2FB-1/") {
			t.Errorf("path = %s", r.URL.EscapedPath())
		}
		_, _ = w.Write([]byte(`{"id":"u","sequence_id":1}`))
	})
	w, err := c.WorkItemByIdentifier(context.Background(), "A/B-1")
	if err != nil || w.ID != "u" {
		t.Errorf("got %+v, %v", w, err)
	}
}

func TestWorkItemExpandedRefs(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"u","state":{"id":"s1","name":"Todo"},"parent":null,"labels":["l1",{"id":"l2"}],"assignees":[]}`))
	})
	w, err := c.WorkItem(context.Background(), "P", "u")
	if err != nil {
		t.Fatal(err)
	}
	if w.State != "s1" || w.Parent != "" || len(w.Labels) != 2 || w.Labels[0] != "l1" || w.Labels[1] != "l2" {
		t.Errorf("got %+v", w)
	}
}

func TestRef(t *testing.T) {
	cases := map[string]Ref{
		`"abc"`:              "abc",
		`null`:               "",
		`{"id":"xyz","a":1}`: "xyz",
		`{}`:                 "",
	}
	for in, want := range cases {
		var r Ref
		if err := json.Unmarshal([]byte(in), &r); err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if r != want {
			t.Errorf("%s: got %q want %q", in, r, want)
		}
	}
	var r Ref
	if err := json.Unmarshal([]byte(`[1]`), &r); err == nil {
		t.Error("an array should not decode as a Ref")
	}
}

func TestStamp(t *testing.T) {
	if got := (&WorkItem{LastActivityAt: "A", UpdatedAt: "B"}).Stamp(); got != "A" {
		t.Errorf("got %q", got)
	}
	if got := (&WorkItem{UpdatedAt: "B"}).Stamp(); got != "B" {
		t.Errorf("got %q", got)
	}
	if got := (&WorkItem{}).Stamp(); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestCalls(t *testing.T) {
	cases := []struct {
		name   string
		call   Call
		method string
		path   string
		body   string
	}{
		{"create", CreateItemCall("P", map[string]any{"name": "x"}), "POST", "projects/P/work-items/", `{"name":"x"}`},
		{"update", UpdateItemCall("P", "I", map[string]any{"name": "y"}), "PATCH", "projects/P/work-items/I/", `{"name":"y"}`},
		{"add module", AddModuleCall("P", "M", "I"), "POST", "projects/P/modules/M/module-issues/", `{"issues":["I"]}`},
		{"remove module", RemoveModuleCall("P", "M", "I"), "DELETE", "projects/P/modules/M/module-issues/I/", ``},
		{"add relation", AddRelationCall("P", "I", "blocked_by", "O"), "POST", "projects/P/work-items/I/relations/", `{"issues":["O"],"relation_type":"blocked_by"}`},
		{"remove relation", RemoveRelationCall("P", "I", "O"), "POST", "projects/P/work-items/I/relations/remove/", `{"related_issue":"O"}`},
		{"add comment", AddCommentCall("P", "I", "<p>x</p>"), "POST", "projects/P/work-items/I/comments/", "{\"comment_html\":\"\\u003cp\\u003ex\\u003c/p\\u003e\"}"},
		{"update comment", UpdateCommentCall("P", "I", "C", "<p>x</p>"), "PATCH", "projects/P/work-items/I/comments/C/", "{\"comment_html\":\"\\u003cp\\u003ex\\u003c/p\\u003e\"}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.call.Method != c.method || c.call.Path != c.path {
				t.Errorf("got %s %s, want %s %s", c.call.Method, c.call.Path, c.method, c.path)
			}
			var got string
			if c.call.Body != nil {
				b, _ := json.Marshal(c.call.Body)
				got = string(b)
			}
			if got != c.body {
				t.Errorf("body = %s, want %s", got, c.body)
			}
		})
	}
}

func TestSend(t *testing.T) {
	later := "2030-01-01T00:00:00Z"
	var method, ctype string
	var body map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, ctype = r.Method, r.Header.Get("Content-Type")
		if r.ContentLength > 0 {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		w.Header().Set("Date", "Mon, 02 Jan 2006 15:04:05 GMT")
		_, _ = w.Write([]byte(`{"id":"new","created_at":"` + later + `","updated_at":"2020-01-01T00:00:00Z"}`))
	})
	var out struct{ ID string }
	when, err := c.Send(context.Background(), CreateItemCall("P", map[string]any{"name": "x"}), &out)
	if err != nil {
		t.Fatal(err)
	}
	if method != "POST" || ctype != "application/json" || body["name"] != "x" {
		t.Errorf("sent %s %s %v", method, ctype, body)
	}
	if out.ID != "new" {
		t.Errorf("out = %+v", out)
	}
	// The result is the later of the Date header and the item's own stamps.
	if want, _ := time.Parse(time.RFC3339, later); !when.Equal(want) {
		t.Errorf("when = %v, want %v", when, want)
	}
}

func TestSendWithoutBodyOrResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.ContentLength > 0 {
			t.Errorf("%s with %d bytes", r.Method, r.ContentLength)
		}
		w.Header().Set("Date", "Mon, 02 Jan 2006 15:04:05 GMT")
		w.WriteHeader(http.StatusNoContent)
	})
	when, err := c.Send(context.Background(), RemoveModuleCall("P", "M", "I"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC); !when.Equal(want) {
		t.Errorf("when = %v", when)
	}
}

func TestSendError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	if _, err := c.Send(context.Background(), AddCommentCall("P", "I", "x"), nil); err == nil {
		t.Fatal("expected an error")
	}
}

func TestSendRejectsNonJSONResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", "Mon, 02 Jan 2006 15:04:05 GMT")
		_, _ = w.Write([]byte(`ok`))
	})
	_, err := c.Send(context.Background(), AddCommentCall("P", "I", "x"), nil)
	if err == nil || !strings.Contains(err.Error(), "decoding response") {
		t.Errorf("err = %v", err)
	}
}
