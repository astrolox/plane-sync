package syncer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/astrolox/plane-sync/internal/item"
)

// pushedThenStamped pushes a local title change to EX-1, then lets someone
// else rename it on Plane with a change stamp this long after our write.
func pushedThenStamped(t *testing.T, after time.Duration) (*env, string, string) {
	t.Helper()
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Ours" })
	e.push().ok(t)
	wrote, err := time.Parse(time.RFC3339Nano, e.row(a).Wrote)
	if err != nil {
		t.Fatalf("row has no usable wrote time: %q", e.row(a).Wrote)
	}
	stamp := wrote.Add(after)
	e.fp.mu.Lock()
	it := e.fp.byIdent(a)
	it.Name, it.Activity = "Theirs", stamp
	e.fp.mu.Unlock()
	e.fp.reset()
	return e, a, ts(stamp)
}

// SPEC "Remote": a stamp at or before wrote + 5 s is the echo of our own write.
func TestStampWithinFiveSecondsOfOurWriteIsOurEcho(t *testing.T) {
	for _, after := range []time.Duration{0, 4 * time.Second, 5 * time.Second} {
		t.Run(after.String(), func(t *testing.T) {
			e, a, stamp := pushedThenStamped(t, after)

			r := e.pull().ok(t)

			if got := e.parse("todo/" + a + ".md").Title; got != "Ours" {
				t.Errorf("file was rewritten from Plane: title = %q", got)
			}
			if strings.TrimSpace(r.out) != "" || strings.TrimSpace(r.err) != "" {
				t.Errorf("an echo was reported:\n%s%s", r.out, r.err)
			}
			if got := e.row(a).Seen; got != stamp {
				t.Errorf("seen = %q, want the echo's stamp %q", got, stamp)
			}
		})
	}
}

func TestStampMoreThanFiveSecondsAfterOurWriteIsARemoteChange(t *testing.T) {
	e, a, _ := pushedThenStamped(t, 5*time.Second+time.Millisecond)

	e.pull().ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "Theirs" {
		t.Errorf("title = %q, want Plane's version", got)
	}
}

func TestEchoOfOurWriteIsNotAConflictWithTheNextLocalEdit(t *testing.T) {
	e, a, _ := pushedThenStamped(t, 3*time.Second)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Priority = "low" })

	e.sync().ok(t)

	if got := e.fp.get(a).Priority; got != "low" {
		t.Errorf("server priority = %q: the echo was taken for a remote change", got)
	}
}

// SPEC "Push": a write that has started is allowed to finish when the run is
// interrupted; the records show exactly what reached Plane, and the rest is
// still a local change.
func TestInterruptedPushRecordsWhatReachedPlane(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Title = "Retitled"
		it.Comments = append(it.Comments, item.Comment{Heading: item.NewHeading, Body: "a new comment"})
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.fp.onWrite = func(method, path string) {
		if method == "PATCH" {
			cancel() // the interrupt arrives while this write is in flight
		}
	}

	r := e.session(opts{}, true, func(s *Session) error { return s.Run(ctx, Push, nil) })

	if !errors.Is(r.e, context.Canceled) {
		t.Fatalf("err = %v, want the run to stop as interrupted\nout: %s\nerr: %s\nwrites: %v", r.e, r.out, r.err, methods(e.fp.writes()))
	}
	if got := e.fp.get(a).Name; got != "Retitled" {
		t.Errorf("the started write did not finish: server name = %q", got)
	}
	if w := e.fp.writes(); len(w) != 1 {
		t.Errorf("writes after the interrupt = %v", methods(w))
	}
	if e.exists("todo/" + a + ".md.tmp") {
		t.Error("temporary file left behind")
	}

	// The comment is still a local change, and only it is sent next time.
	e.fp.onWrite = nil
	e.fp.reset()
	e.push().ok(t)
	w := e.fp.writes()
	if len(w) != 1 || w[0].Method != "POST" || !strings.HasSuffix(w[0].Path, "/comments/") {
		t.Errorf("second push sent %v, want just the comment", methods(w))
	}
	e.clean(t)
}
