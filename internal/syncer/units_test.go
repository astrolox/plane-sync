package syncer

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

func TestShortID(t *testing.T) {
	if got := shortID("7f3a9e12-aaaa-bbbb-cccc-ddddeeeeffff", 6); got != "c-7f3a9e" {
		t.Errorf("got %q", got)
	}
	if got := shortID("7f3a9e12-aaaa-bbbb-cccc-ddddeeeeffff", 12); got != "c-7f3a9e12aaaa" {
		t.Errorf("got %q", got)
	}
	if got := shortID("ab", 6); got != "c-ab" {
		t.Errorf("short input: %q", got)
	}
}

func TestShortIDsLengthenOnlyOnCollision(t *testing.T) {
	cs := []plane.Comment{
		{ID: "aaaaaaaa-1111-0000-0000-000000000000"},
		{ID: "aaaaaaaa-2222-0000-0000-000000000000"},
		{ID: "bbbbbbbb-1111-0000-0000-000000000000"},
	}
	got := shortIDs(cs)
	if got[cs[0].ID] != "c-aaaaaaaa1111" || got[cs[1].ID] != "c-aaaaaaaa2222" || got[cs[2].ID] != "c-bbbbbb" {
		t.Errorf("got %v", got)
	}
}

func TestCommentUUID(t *testing.T) {
	cs := []plane.Comment{
		{ID: "aaaaaaaa-1111-0000-0000-000000000000"},
		{ID: "aaaaaaaa-2222-0000-0000-000000000000"},
		{ID: "bbbbbbbb-1111-0000-0000-000000000000"},
	}
	if got, err := commentUUID(cs, "c-bbbbbb"); err != nil || got != cs[2].ID {
		t.Errorf("got %q %v", got, err)
	}
	if got, err := commentUUID(cs, "c-aaaaaaaa2222"); err != nil || got != cs[1].ID {
		t.Errorf("got %q %v", got, err)
	}
	if _, err := commentUUID(cs, "c-aaaaaa"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := commentUUID(cs, "c-ffffff"); err == nil || !strings.Contains(err.Error(), "not on the server") {
		t.Errorf("missing: %v", err)
	}
}

func TestLookup(t *testing.T) {
	m := map[string]string{"u1": "Todo", "u2": "Done", "u3": "Dup", "u4": "Dup"}
	if got, err := lookup("state", m, "Todo"); err != nil || got != "u1" {
		t.Errorf("got %q %v", got, err)
	}
	_, err := lookup("state", m, "Nope")
	if err == nil || !strings.Contains(err.Error(), `unknown state "Nope"`) || !strings.Contains(err.Error(), "Done, Dup, Dup, Todo") {
		t.Errorf("unknown: %v", err)
	}
	if _, err := lookup("state", m, "Dup"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := lookup("state", m, "todo"); err == nil {
		t.Error("lookup should be case-sensitive")
	}
	got, err := lookupAll("state", m, []string{"Todo", "Done"})
	if err != nil || len(got) != 2 || got[0] != "u1" || got[1] != "u2" {
		t.Errorf("lookupAll: %v %v", got, err)
	}
	if got, err := lookupAll("state", m, nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty lookupAll must be a non-nil empty list (it is sent as []): %#v %v", got, err)
	}
	if _, err := lookupAll("state", m, []string{"Todo", "Nope"}); err == nil {
		t.Error("lookupAll should fail on an unknown name")
	}
}

func TestSets(t *testing.T) {
	if !sameSet([]string{"b", "a", "a"}, []string{"a", "b"}) {
		t.Error("order and duplicates should not matter")
	}
	if sameSet([]string{"a"}, []string{"a", "b"}) || sameSet([]string{"a"}, nil) {
		t.Error("different sets compared equal")
	}
	if !sameSet(nil, []string{}) {
		t.Error("nil and empty differ")
	}
	in := []string{"b", "a"}
	asSet(in)
	if in[0] != "b" {
		t.Error("asSet sorted its argument")
	}
}

func TestAfter(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"2026-01-01T10:00:01Z", "2026-01-01T10:00:00Z", true},
		{"2026-01-01T10:00:00Z", "2026-01-01T10:00:01Z", false},
		{"2026-01-01T10:00:00Z", "2026-01-01T10:00:00Z", false},
		{"2026-01-01T10:00:00.000001Z", "2026-01-01T10:00:00Z", true},
		{"2026-01-01T11:00:00+01:00", "2026-01-01T10:00:00Z", false}, // same instant
		{"2026-01-01T10:00:00Z", "", true},                           // unparsable: different means after
		{"x", "x", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got := after(c.a, c.b); got != c.want {
			t.Errorf("after(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestChangedOnPlane(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	f := func(d time.Duration) string { return formatTime(base.Add(d)) }
	cases := []struct {
		name  string
		row   store.Row
		stamp string
		want  bool
	}{
		{"not newer than seen", store.Row{Seen: f(0)}, f(0), false},
		{"older than seen", store.Row{Seen: f(time.Hour)}, f(0), false},
		{"newer, never wrote", store.Row{Seen: f(0)}, f(time.Minute), true},
		{"echo of our own write", store.Row{Seen: f(0), Wrote: f(time.Minute)}, f(time.Minute + time.Second), false},
		{"echo within the grace period", store.Row{Seen: f(0), Wrote: f(time.Minute)}, f(time.Minute + echoGrace), false},
		{"someone else after our write", store.Row{Seen: f(0), Wrote: f(time.Minute)}, f(time.Minute + echoGrace + time.Second), true},
		{"in conflict", store.Row{Seen: f(0), Wrote: f(time.Minute), ConflictSeen: f(time.Minute)}, f(time.Minute + time.Second), true},
		{"unparsable wrote", store.Row{Seen: f(0), Wrote: "garbage"}, f(time.Minute), true},
	}
	for _, c := range cases {
		if got := changedOnPlane(&c.row, c.stamp); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHashOf(t *testing.T) {
	if hashOf([]byte("a")) != hashOf([]byte("a")) || hashOf([]byte("a")) == hashOf([]byte("b")) {
		t.Error("hash is not a function of the content")
	}
	if len(hashOf(nil)) != 64 {
		t.Errorf("len = %d", len(hashOf(nil)))
	}
}

func TestEstimates(t *testing.T) {
	if rateLimitTime(60) != time.Minute || rateLimitTime(0) != 0 || rateLimitTime(30) != 30*time.Second {
		t.Errorf("rateLimitTime: %v %v", rateLimitTime(60), rateLimitTime(30))
	}
	cases := map[time.Duration]string{
		0:                  "about 1m (approximate)",
		time.Second:        "about 1m (approximate)",
		time.Minute:        "about 1m (approximate)",
		time.Minute + 1:    "about 2m (approximate)",
		10*time.Minute - 1: "about 10m (approximate)",
	}
	for d, want := range cases {
		if got := approx(d); got != want {
			t.Errorf("approx(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestProgressRemainingUsesTheSlowerEstimate(t *testing.T) {
	now := time.Now()
	p := &progress{total: 100, done: 5, requests: 60, since: now.Add(-time.Hour)}
	if got := p.remaining(now); got != time.Minute {
		t.Errorf("before the sample size, only the rate limit counts: %v", got)
	}
	p.done = paceSample
	if got := p.remaining(now); got < 8*time.Hour { // an hour per 10 items, 90 to go
		t.Errorf("measured pace ignored: %v", got)
	}
}

func TestBodyText(t *testing.T) {
	got := bodyText(map[string]any{"b": "two\nlines", "a": nil, "c": strings.Repeat("x", 200)})
	if !strings.HasPrefix(got, "\n    a: null\n    b: two\\nlines\n    c: xxx") || !strings.HasSuffix(got, "...") {
		t.Errorf("got %q", got)
	}
	if bodyText(nil) != "" {
		t.Error("nil body")
	}
	if got := bodyText(map[string]any{"k": strings.Repeat("é", 100)}); strings.Contains(got, "\uFFFD") {
		t.Errorf("truncation split a character: %q", got)
	}
}

func TestOrDash(t *testing.T) {
	if orDash("") != "-" || orDash("x") != "x" {
		t.Error("orDash")
	}
}

func TestExpect(t *testing.T) {
	// expect is only used for the estimate, but it must agree with what one()
	// does for the common cases. Drive it through a real environment.
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "x" })
	e.fp.edit("EX-2", func(it *fItem) { it.Name = "remote" })

	var fetchA, pushA, fetchB bool
	e.session(opts{}, true, func(s *Session) error {
		r := &run{Session: s, mode: Sync, refused: map[string]bool{}, touched: map[string]time.Time{}}
		if err := s.loadStamps(context.Background()); err != nil {
			return err
		}
		w := r.expect(a)
		fetchA, pushA = w.fetch, w.push
		fetchB = r.expect("EX-2").fetch
		return nil
	}).ok(t)
	if fetchA || !pushA {
		t.Errorf("locally changed item: fetch %v push %v", fetchA, pushA)
	}
	if !fetchB {
		t.Error("remotely changed item should need a fetch")
	}
}

func TestScanFiles(t *testing.T) {
	e := newEnv(t)
	e.write("a/EX-1.md", "---\nid: EX-1\ntitle: One\n---\n")
	e.write("a/EX-1.md.remote", "---\nid: EX-1\ntitle: One remote\n---\n")
	e.write("b/new.md", "---\ntitle: No id\n---\n")
	e.write("b/broken.md", "---\nid: EX-3\ntitle: [oops\n---\n")
	e.write("b/broken-no-id.md", "---\ntitle: [oops\n---\n")
	e.write("notes.md", "plain markdown\n")
	e.write("other.txt", "---\ntitle: not md\n---\n")
	e.write(".hidden/EX-9.md", "---\nid: EX-9\ntitle: hidden\n---\n")
	e.write(".EX-8.md", "---\nid: EX-8\ntitle: dotfile\n---\n")

	l, err := scan(e.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.byID) != 2 || l.byID["EX-1"] == nil || l.byID["EX-3"] == nil {
		t.Errorf("byID = %v", l.ids())
	}
	if l.byID["EX-3"].err == nil || l.byID["EX-3"].it != nil {
		t.Error("the broken file should have an error and no item")
	}
	if len(l.noID) != 2 {
		t.Errorf("noID = %d files", len(l.noID))
	}
	if got := l.remotes["EX-1"]; !strings.HasSuffix(got, "a/EX-1.md.remote") {
		t.Errorf("remotes = %v", l.remotes)
	}
	if fmt.Sprint(l.ids()) != "[EX-1 EX-3]" {
		t.Errorf("ids = %v", l.ids())
	}
}
