package syncer

import (
	"slices"
	"strings"
	"testing"

	"github.com/astrolox/plane-sync/internal/item"
)

// ---------------------------------------------------------------------------
// SPEC "Item file format": relations may name items of other projects.

func TestPullNamesRelatedItemsOfOtherProjects(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	other := e.fp.addOtherProject("Elsewhere")[0]
	oid, aid := e.fp.get(other).ID, e.fp.get(a).ID
	e.fp.edit(a, func(it *fItem) { it.Rel["blocked_by"] = []string{oid} })
	e.fp.mu.Lock()
	e.fp.items[oid].Rel["blocking"] = []string{aid}
	e.fp.mu.Unlock()

	e.pull().ok(t)

	if got := e.parse("todo/" + a + ".md"); !got.HasRelation("blocked_by", other) {
		t.Errorf("relations = %v, want blocked_by %s", got.Relations, other)
	}
	e.clean(t)
}

func TestPushRelatesToAnItemOfAnotherProject(t *testing.T) {
	e, a, _ := pulled(t)
	other := e.fp.addOtherProject("Elsewhere", "Another")
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("relates_to", other[1], true) })

	e.push().ok(t)

	aid, oid := e.fp.get(a).ID, e.fp.get(other[1]).ID
	if !slices.Contains(e.fp.get(a).Rel["relates_to"], oid) || !slices.Contains(e.fp.get(other[1]).Rel["relates_to"], aid) {
		t.Errorf("relation missing on the server: %v / %v", e.fp.get(a).Rel, e.fp.get(other[1]).Rel)
	}
	e.clean(t)
}

func TestPushRefusesAnUnknownItemOfAnotherProject(t *testing.T) {
	e, a, _ := pulled(t)
	e.fp.addOtherProject("Elsewhere")
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("relates_to", "OTH-99", true) })

	e.push().refused(t, `unknown item "OTH-99"`)

	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("sent: %v", methods(w))
	}
}

// ---------------------------------------------------------------------------
// SPEC "pull": a deleted file of an item that changed on Plane is restored
// from Plane's version.

func TestPullRestoresDeletedFileFromPlanesVersionIfItChangedThere(t *testing.T) {
	e, a, _ := pulled(t)
	e.remove("todo/" + a + ".md")
	e.fp.edit(a, func(it *fItem) { it.Name = "Renamed on Plane" })

	r := e.pull().ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "Renamed on Plane" {
		t.Errorf("restored title = %q, want Plane's version", got)
	}
	if !strings.Contains(r.out, "restore "+a) {
		t.Errorf("no report of the restore:\n%s", r.out)
	}
	e.clean(t)
}

// ---------------------------------------------------------------------------
// SPEC "Dry run": later steps see the earlier ones' results, so push -n
// includes the edits the consistency pass would make to other files.

func TestDryRunPushMatchesWhatARealPushWouldSend(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, true) })
	bBefore := e.read("done/" + b + ".md")

	dry := e.run(opts{dry: true}, Push).ok(t)

	if w := e.fp.writes(); len(w) != 0 {
		t.Fatalf("a dry run sent %v", methods(w))
	}
	if e.read("done/"+b+".md") != bBefore {
		t.Error("a dry run edited the other item's file")
	}
	if !strings.Contains(dry.out, "would: ") || !strings.Contains(dry.out, "update relations in") || !strings.Contains(dry.out, b+".md") {
		t.Errorf("the dry run does not show the edit to %s's file:\n%s", b, dry.out)
	}
	if strings.Contains(dry.err, "CONFLICT") {
		t.Errorf("the dry run reports a conflict a real run would not:\n%s", dry.err)
	}
	dryRelationWrites := strings.Count(dry.out, "/relations/")

	e.push().ok(t)
	realRelationWrites := 0
	for _, w := range e.fp.writes() {
		if strings.Contains(w.Path, "/relations/") {
			realRelationWrites++
		}
	}
	if dryRelationWrites != realRelationWrites || realRelationWrites != 1 {
		t.Errorf("relation writes: dry run would make %d, real run made %d, want 1 each\n%s", dryRelationWrites, realRelationWrites, dry.out)
	}
}

// ---------------------------------------------------------------------------
// SPEC "Item file format": a comment id is c- and six hex digits, or twelve if
// two comments on the item would otherwise share one.

func TestNewCommentGetsATwelveDigitIDWhenSixWouldCollide(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Has a comment", "Todo", nil)
	// The id Plane will give the next new comment starts the same as this one's.
	next := uuidFor("comment-new", e.fp.nextUUID+1)
	existing := next[:8] + "-0000-4000-8000-000000000001"
	e.fp.edit(a, func(it *fItem) {
		it.Comments = []*fComment{{ID: existing, HTML: "<p>old</p>", Actor: e.fp.memberID("jane"), Created: it.Created, Updated: it.Created}}
	})
	e.pull().ok(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Comments = append(it.Comments, item.Comment{Heading: item.NewHeading, Body: "second"})
	})

	e.push().ok(t)

	got := e.parse("todo/" + a + ".md").Comments
	if len(got) != 2 {
		t.Fatalf("comments = %+v", got)
	}
	if len(got[0].ID) != len("c-")+6 {
		t.Errorf("existing comment id = %q, want six digits", got[0].ID)
	}
	if want := "c-" + strings.ReplaceAll(next, "-", "")[:12]; got[1].ID != want {
		t.Errorf("new comment id = %q, want %q", got[1].ID, want)
	}
	if got[0].ID[2:] != got[1].ID[2:8] {
		t.Errorf("the ids %q and %q do not collide as the test intends", got[0].ID, got[1].ID)
	}
}

// ---------------------------------------------------------------------------
// SPEC "Item file format": priority is none when unset.

func TestUnsetPriorityIsNone(t *testing.T) {
	t.Run("on Plane", func(t *testing.T) {
		e := newEnv(t)
		a := e.fp.seed("No priority", "Todo", func(it *fItem) { it.Priority = "" })

		e.pull().ok(t)

		if got := e.parse("todo/" + a + ".md").Priority; got != "none" {
			t.Errorf("priority = %q, want none", got)
		}
		e.clean(t)
	})
	t.Run("in a file being pushed", func(t *testing.T) {
		e, a, _ := pulled(t) // EX-1 has priority high
		path := "todo/" + a + ".md"
		var kept []string
		for _, l := range strings.Split(e.read(path), "\n") {
			if !strings.HasPrefix(l, "priority:") {
				kept = append(kept, l)
			}
		}
		e.write(path, strings.Join(kept, "\n"))

		e.push().ok(t)

		if got := e.fp.get(a).Priority; got != "none" {
			t.Errorf("server priority = %q, want none", got)
		}
	})
	t.Run("in a new item", func(t *testing.T) {
		e, _, _ := pulled(t)
		e.write("draft.md", "---\ntitle: No priority\nstate: Todo\n---\n")

		e.push().ok(t)

		if got := e.fp.get("EX-3").Priority; got != "none" {
			t.Errorf("server priority = %q, want none", got)
		}
	})
}

// ---------------------------------------------------------------------------
// SPEC "status".

func (e *env) statusDiff(items ...string) result {
	e.t.Helper()
	return e.session(opts{dry: true}, false, func(s *Session) error { return s.Status(items, true) })
}

func TestStatusDiffOfANewFile(t *testing.T) {
	e, a, _ := pulled(t)
	dropRows(t, e, a) // the file now has an id but no record of a previous sync

	r := e.statusDiff().ok(t)

	if !strings.Contains(r.out, "new") || !strings.Contains(r.out, a) {
		t.Errorf("status does not list %s as new:\n%s", a, r.out)
	}
	if !strings.Contains(r.out, "(none)") || !strings.Contains(r.out, "+title: First item") {
		t.Errorf("no diff against nothing:\n%s", r.out)
	}
}

func TestStatusListsAConflictWhoseFileIsUnchanged(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT "+a)
	e.write("todo/"+a+".md", e.row(a).Base) // back to what was last synced

	r := e.status().ok(t)

	if !strings.Contains(r.out, "conflict") || !strings.Contains(r.out, a+".md.remote") || !strings.Contains(r.out, "plane-sync resolve "+a) {
		t.Errorf("status = %s", r.out)
	}
	if strings.Contains(r.out, "no local changes") {
		t.Errorf("a conflict was reported as no changes:\n%s", r.out)
	}
}

// ---------------------------------------------------------------------------
// SPEC "push": a forced push over a conflict makes comments match the file; a
// comment that Plane has since lost is dropped from the file with a notice.

func TestForcedPushDropsACommentPlaneNoLongerHas(t *testing.T) {
	e, a := itemWithComment(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Local title" })
	e.fp.edit(a, func(it *fItem) {
		it.Name = "Remote title"
		it.Comments = nil // deleted on Plane
	})
	e.sync().refused(t, "CONFLICT "+a)
	e.fp.reset()

	r := e.run(opts{force: true}, Push, a).ok(t)

	if !strings.Contains(r.out, "no longer exists on Plane; dropped from the file") {
		t.Errorf("no notice:\n%s", r.out)
	}
	if got := e.parse("todo/" + a + ".md"); len(got.Comments) != 0 {
		t.Errorf("the file still has %d comment(s)", len(got.Comments))
	}
	for _, w := range e.fp.writes() {
		if strings.Contains(w.Path, "/comments/") {
			t.Errorf("a comment write was sent: %s %s", w.Method, w.Path)
		}
	}
	e.clean(t)
}

// ---------------------------------------------------------------------------
// SPEC "Change detection": deleted on both sides.

func TestItemDeletedLocallyAndOnPlaneIsForgottenByPull(t *testing.T) {
	e, _, b := pulled(t)
	e.remove("done/" + b + ".md")
	e.fp.archive(b)

	// push neither sends nor deletes anything, and says what pull will do.
	r := e.push().ok(t)
	if !strings.Contains(r.err, "deleted locally and gone from the server") {
		t.Errorf("push gave no warning:\n%s", r.err)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("push sent %v", methods(w))
	}
	if e.row(b) == nil {
		t.Fatal("push forgot the item")
	}

	r = e.pull().ok(t)

	if !strings.Contains(r.out, b+" is deleted or archived on Plane") {
		t.Errorf("pull said nothing:\n%s", r.out)
	}
	if e.row(b) != nil {
		t.Error("the record remains")
	}
	e.clean(t)
}

// ---------------------------------------------------------------------------
// SPEC "sync": deleted files are handled as in pull, so they are restored.

func TestSyncRestoresDeletedFile(t *testing.T) {
	e, a, _ := pulled(t)
	want := e.read("todo/" + a + ".md")
	e.remove("todo/" + a + ".md")
	e.fp.reset()

	e.sync().ok(t)

	if got := e.read("todo/" + a + ".md"); got != want {
		t.Errorf("restored file differs:\n%s\nwant\n%s", got, want)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("sent: %v", methods(w))
	}
	e.clean(t)
}
