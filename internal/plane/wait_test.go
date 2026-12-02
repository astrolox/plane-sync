package plane

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// SPEC "Requests, pacing and progress": a request unanswered for 30 s is
// reported, and again every 30 s. The interval is shortened here.
func TestSlowRequestIsReportedRepeatedly(t *testing.T) {
	prevInterval, prevLog := waitNotice, slog.Default()
	waitNotice = 20 * time.Millisecond
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { waitNotice = prevInterval; slog.SetDefault(prevLog) })

	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.do(context.Background(), http.MethodGet, "work-items/8d6b6cf8-e680-4f74-876b-a203a91c471b/", nil, nil); err != nil {
		t.Fatal(err)
	}

	got := strings.Count(buf.String(), "still waiting for Plane")
	if got < 2 {
		t.Errorf("reported %d times, want it repeated:\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "GET work-items/…/") || strings.Contains(buf.String(), "8d6b6cf8") {
		t.Errorf("the report should name the request without its UUID:\n%s", buf.String())
	}
}

func TestPromptRequestIsNotReported(t *testing.T) {
	prevInterval, prevLog := waitNotice, slog.Default()
	waitNotice = time.Hour
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { waitNotice = prevInterval; slog.SetDefault(prevLog) })

	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{}`)) })
	if _, err := c.do(context.Background(), http.MethodGet, "x/", nil, nil); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("logged: %s", buf.String())
	}
}
