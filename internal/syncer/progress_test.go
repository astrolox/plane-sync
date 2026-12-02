package syncer

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// captureLog collects what the tool logs (its progress goes there) until the
// test ends.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// steppingClock makes every reading of the progress clock 4 s later than the
// one before, and restores the real clock after the test.
func steppingClock(t *testing.T) {
	t.Helper()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now = func() time.Time { at = at.Add(4 * time.Second); return at }
	t.Cleanup(func() { now = time.Now })
}

func seedMany(e *env, n int) {
	for i := 0; i < n; i++ {
		e.fp.seed("Item", "Todo", nil)
	}
}

func lines(log, msg string) []string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "msg="+msg) {
			out = append(out, l)
		}
	}
	return out
}

// SPEC "Requests, pacing and progress": the plan and estimate, a progress line
// before the first item and then at most one every 10 s, and "finished".
func TestProgressAnnouncesPacesAndFinishes(t *testing.T) {
	e := newEnv(t)
	seedMany(e, 7)
	log := captureLog(t)
	steppingClock(t)

	e.pull().ok(t)

	text := log.String()
	counted := lines(text, `"counted the work; reading project settings"`)
	if len(counted) != 1 || !strings.Contains(counted[0], "to_fetch=7") || !strings.Contains(counted[0], "on_plane=7") {
		t.Errorf("work count = %v\n%s", counted, text)
	}
	est := lines(text, `"estimated time"`)
	if len(est) != 1 || !strings.Contains(est[0], "approximate") || !strings.Contains(est[0], "longer if Plane is slow") {
		t.Errorf("estimate = %v", est)
	}
	// The clock moves 4 s per reading, so a line is due at the 1st, 4th and 7th item.
	prog := lines(text, "progress")
	if len(prog) != 3 {
		t.Fatalf("progress lines = %d, want 3:\n%s", len(prog), strings.Join(prog, "\n"))
	}
	for i, n := range []string{"EX-1", "EX-4", "EX-7"} {
		if !strings.Contains(prog[i], "item="+n) || !strings.Contains(prog[i], "of=7") || !strings.Contains(prog[i], "elapsed=") || !strings.Contains(prog[i], "remaining=") {
			t.Errorf("progress line %d = %s", i, prog[i])
		}
	}
	fin := lines(text, "finished")
	if len(fin) != 1 || !strings.Contains(fin[0], "items=7") || !strings.Contains(fin[0], "elapsed=") {
		t.Errorf("finished = %v", fin)
	}
	if strings.Index(text, "finished") < strings.LastIndex(text, "msg=progress") {
		t.Error("finished came before the last progress line")
	}
}

func TestRunWithNothingToFetchPrintsNoProgress(t *testing.T) {
	e := newEnv(t)
	seedMany(e, 3)
	e.pull().ok(t)
	e.fp.reset()
	log := captureLog(t)

	e.pull().ok(t)

	for _, quiet := range []string{"progress", "estimated time", "finished", "counted the work"} {
		if strings.Contains(log.String(), quiet) {
			t.Errorf("a no-change pull logged %q:\n%s", quiet, log)
		}
	}
	if got := e.fp.requestCount(); got != 1 {
		t.Errorf("a no-change pull made %d requests, want 1", got)
	}
}

func TestEstimateIsRoundedUpToAFullMinute(t *testing.T) {
	e := newEnv(t)
	seedMany(e, 31) // 1 + 4 + 2 modules + 1 list + 31*2 = 70 requests: just over a minute
	log := captureLog(t)

	e.pull().ok(t)

	est := lines(log.String(), `"estimated time"`)
	if len(est) != 1 || !strings.Contains(est[0], "about 2m (approximate)") {
		t.Errorf("estimate = %v, want a rounded-up 2m", est)
	}
}
