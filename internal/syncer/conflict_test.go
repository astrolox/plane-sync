package syncer

import (
	"strings"
	"testing"

	"github.com/astrolox/plane-sync/internal/item"
)

// conflicted returns an environment where EX-1 has been changed both here and
// on Plane.
func conflicted(t *testing.T) (*env, string) {
	t.Helper()
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Local title" })
	e.fp.edit(a, func(it *fItem) { it.Name = "Remote title" })
	return e, a
}

func TestConflictIsRefusedByEveryCommand(t *testing.T) {
	for name, run := range map[string]func(e *env) result{
		"push": func(e *env) result { return e.push() },
		"pull": func(e *env) result { return e.pull() },
		"sync": func(e *env) result { return e.sync() },
	} {
		t.Run(name, func(t *testing.T) {
			e, a := conflicted(t)
			local := e.read("todo/" + a + ".md")

			r := run(e).refused(t, "CONFLICT "+a)

			if e.read("todo/"+a+".md") != local {
				t.Error("local file was touched")
			}
			if remote := e.read("todo/" + a + ".md.remote"); !strings.Contains(remote, "title: Remote title") {
				t.Errorf(".remote file = %s", remote)
			}
			if w := e.fp.writes(); len(w) != 0 {
				t.Errorf("server was written: %v", methods(w))
			}
			if got := e.fp.get(a).Name; got != "Remote title" {
				t.Errorf("server name = %q", got)
			}
			for _, want := range []string{"Changed locally:", "-title: First item", "+title: Local title", "Changed on Plane:", "+title: Remote title", "plane-sync resolve " + a} {
				if !strings.Contains(r.err, want) {
					t.Errorf("message lacks %q:\n%s", want, r.err)
				}
			}
			if row := e.row(a); row.ConflictSeen == "" {
				t.Error("row does not record the conflict")
			}
		})
	}
}

func TestConflictIsReportedAgainUntilResolved(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT "+a)
	e.sync().refused(t, "CONFLICT "+a)
	if s := e.status().ok(t); !strings.Contains(s.out, "conflict") || !strings.Contains(s.out, ".remote") {
		t.Errorf("status = %s", s.out)
	}
}

func TestResolveThenPushSendsOnlyTheMergedDifference(t *testing.T) {
	e, a := conflicted(t)
	e.pull().refused(t, "CONFLICT")

	// Merge by hand: the server's other changes plus mine.
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Merged title" })
	e.resolve(a).ok(t)

	if e.exists("todo/" + a + ".md.remote") {
		t.Error(".remote file remains")
	}
	if s := e.status().ok(t); !strings.Contains(s.out, "changed") {
		t.Errorf("status = %s", s.out)
	}
	e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 1 || len(w[0].Body) != 1 || w[0].Body["name"] != "Merged title" {
		t.Errorf("writes = %+v", w)
	}
	if got := e.fp.get(a).Name; got != "Merged title" {
		t.Errorf("server name = %q", got)
	}
	e.clean(t)
}

func TestResolveWhenMergedFileEqualsServer(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT")
	// Accept the server's version entirely.
	e.write("todo/"+a+".md", e.read("todo/"+a+".md.remote"))
	e.resolve(a).ok(t)
	e.fp.reset()
	e.clean(t)
}

func TestResolveWithoutConflictIsRefused(t *testing.T) {
	e, a, _ := pulled(t)
	e.resolve(a).refused(t, "no conflict to resolve")
	e.resolve("EX-99").refused(t, "no conflict to resolve")
}

func TestResolveRefusesAnUnparsableFile(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT")

	e.write("todo/"+a+".md.remote", "garbage")
	e.resolve(a).refused(t, "does not parse")

	e.write("todo/"+a+".md.remote", e.read("todo/"+a+".md"))
	e.write("todo/"+a+".md", "---\nid: "+a+"\ntitle: [broken\n---\n")
	e.resolve(a).refused(t, "does not parse")
}

func TestForcedPushOverwritesTheServer(t *testing.T) {
	e, a := conflicted(t)
	e.fp.edit(a, func(it *fItem) { it.Priority = "urgent" }) // a remote-only change, also lost
	e.sync().refused(t, "CONFLICT")
	e.fp.reset()

	r := e.run(opts{force: true}, Push, a).ok(t)

	srv := e.fp.get(a)
	if srv.Name != "Local title" || srv.Priority != "high" {
		t.Errorf("server = %+v", srv)
	}
	if !strings.Contains(r.out, "whole item, overwriting Plane") {
		t.Errorf("output: %s", r.out)
	}
	if e.exists("todo/" + a + ".md.remote") {
		t.Error(".remote file remains")
	}
	e.clean(t)
}

func TestForcedPullOverwritesTheFile(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT")

	e.run(opts{force: true}, Pull, a).ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "Remote title" {
		t.Errorf("title = %q", got)
	}
	if e.exists("todo/" + a + ".md.remote") {
		t.Error(".remote file remains")
	}
	e.clean(t)
}

func TestSameChangeOnBothSidesIsNotAConflict(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Agreed" })
	e.fp.edit(a, func(it *fItem) { it.Name = "Agreed" })

	r := e.sync().ok(t)

	if !strings.Contains(r.out, "identical") {
		t.Errorf("output: %s", r.out)
	}
	if e.exists("todo/" + a + ".md.remote") {
		t.Error("a .remote file was written")
	}
	e.clean(t)
}

func TestDifferentFieldsOnBothSidesIsStillAConflict(t *testing.T) {
	// There is no field-level merging: the whole item is compared.
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Local" })
	e.fp.edit(a, func(it *fItem) { it.Priority = "urgent" })
	e.sync().refused(t, "CONFLICT "+a)
}

func TestConflictFileMovesWithItsItem(t *testing.T) {
	e, a := conflicted(t)
	e.sync().refused(t, "CONFLICT")
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.State = "In Progress" })

	e.sync().refused(t, "CONFLICT") // still unresolved; the layout is applied at the end

	if !e.exists("in-progress/"+a+".md") || !e.exists("in-progress/"+a+".md.remote") {
		t.Errorf("files not together. %s", e.tree())
	}
	if e.exists("todo") {
		t.Errorf("old directory remains. %s", e.tree())
	}
}

func TestDryRunConflictWritesNoRemoteFile(t *testing.T) {
	e, a := conflicted(t)
	r := e.run(opts{dry: true}, Sync)
	if r.e != ErrRefused || !strings.Contains(r.err, "CONFLICT "+a) {
		t.Fatalf("got %v\n%s", r.e, r.err)
	}
	if e.exists("todo/" + a + ".md.remote") {
		t.Error("dry run wrote the .remote file")
	}
	if e.row(a).ConflictSeen != "" {
		t.Error("dry run recorded the conflict")
	}
}

func TestPushRefusesWhenArchivedOnPlaneAndNothingIsSent(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Edited" })
	e.fp.archive(a)
	e.sync().refused(t, "changed locally but deleted or archived")
	if len(e.fp.writes()) != 0 {
		t.Error("something was sent")
	}
}

// --- relationship consistency (no API calls) ---

func TestFixRelationshipsCopiesAnAddition(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("relates_to", b, true) })

	r := e.fixRelations(false).ok(t)

	if !strings.Contains(r.out, "+relates_to "+a) {
		t.Errorf("output: %s", r.out)
	}
	if !e.parse("done/"+b+".md").HasRelation("relates_to", a) {
		t.Error("the other file was not updated")
	}
	if e.fp.requestCount() != 0 {
		t.Errorf("fix-relationships made %d API calls", e.fp.requestCount())
	}
	// Running it again finds nothing to do.
	if r := e.fixRelations(false).ok(t); strings.TrimSpace(r.out) != "" {
		t.Errorf("second run: %s", r.out)
	}
}

func TestFixRelationshipsUsesTheInverseType(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("start_after", b, true) })
	e.fixRelations(false).ok(t)
	if !e.parse("done/"+b+".md").HasRelation("start_before", a) {
		t.Errorf("relations = %v", e.parse("done/"+b+".md").Relations)
	}
}

func TestFixRelationshipsCopiesARemoval(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("A", "Todo", nil)
	b := e.fp.seed("B", "Todo", nil)
	aID, bID := e.fp.get(a).ID, e.fp.get(b).ID
	e.fp.edit(a, func(it *fItem) { it.Rel["blocked_by"] = []string{bID} })
	e.fp.edit(b, func(it *fItem) { it.Rel["blocking"] = []string{aID} })
	e.pull().ok(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, false) })

	e.fixRelations(false).ok(t)

	if e.parse("todo/"+b+".md").HasRelation("blocking", a) {
		t.Error("the removal was not copied")
	}
}

func TestFixRelationshipsDryRun(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("relates_to", b, true) })
	before := e.read("done/" + b + ".md")

	r := e.fixRelations(true).ok(t)

	if !strings.Contains(r.out, "would: update relations") {
		t.Errorf("output: %s", r.out)
	}
	if e.read("done/"+b+".md") != before {
		t.Error("dry run wrote")
	}
}

func TestFixRelationshipsRefusesDisagreeingFiles(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("A", "Todo", nil)
	b := e.fp.seed("B", "Todo", nil)
	aID := e.fp.get(a).ID
	// The server holds one side only.
	e.fp.edit(b, func(it *fItem) { it.Rel["blocking"] = []string{aID} })
	e.pull().ok(t)
	// A adds blocked_by B while B drops blocking A.
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, true) })
	e.editItem("todo/"+b+".md", func(it *item.Item) { it.SetRelation("blocking", a, false) })
	aBefore, bBefore := e.read("todo/"+a+".md"), e.read("todo/"+b+".md")
	e.fp.reset()

	e.push().refused(t, "their files disagree about a relation")

	if e.read("todo/"+a+".md") != aBefore || e.read("todo/"+b+".md") != bBefore {
		t.Error("a refused file was edited")
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("sent: %v", methods(w))
	}
}

func TestFixRelationshipsIgnoresItemsWithoutFiles(t *testing.T) {
	e, a, b := pulled(t)
	e.remove("done/" + b + ".md")
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("relates_to", b, true) })
	e.fixRelations(false).ok(t) // the server keeps both sides consistent
}

// --- status ---

func TestStatus(t *testing.T) {
	e, a, b := pulled(t)
	e.fp.reset()

	if r := e.status().ok(t); !strings.Contains(r.out, "no local changes") {
		t.Errorf("clean status: %s", r.out)
	}

	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Changed here" })
	e.remove("done/" + b + ".md")
	e.write("draft.md", newItemFile(t, &item.Item{Title: "Draft", State: "Todo"}))
	e.write("with-id.md", newItemFile(t, &item.Item{ID: "EX-77", Title: "Has an id", State: "Todo"}))

	r := e.status().ok(t)
	for _, want := range []string{"changed", a, "deleted", b, "new", "draft.md", "EX-77"} {
		if !strings.Contains(r.out, want) {
			t.Errorf("status lacks %q:\n%s", want, r.out)
		}
	}
	if strings.Contains(r.out, "+title: Changed here") {
		t.Error("diff shown without --diff")
	}
	if n := e.fp.requestCount(); n != 0 {
		t.Errorf("status made %d API calls", n)
	}
}

func TestStatusDiff(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Changed here" })

	r := e.session(opts{dry: true}, false, func(s *Session) error { return s.Status(nil, true) }).ok(t)
	if !strings.Contains(r.out, "-title: First item") || !strings.Contains(r.out, "+title: Changed here") {
		t.Errorf("no diff:\n%s", r.out)
	}
}

func TestStatusNamedItems(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Changed here" })

	r := e.status(a, b).ok(t)
	if !strings.Contains(r.out, "+title: Changed here") { // naming an item shows its diff
		t.Errorf("no diff for a named item:\n%s", r.out)
	}
	if !strings.Contains(r.out, "unchanged") {
		t.Errorf("unchanged item not listed when named:\n%s", r.out)
	}
	e.status("EX-404").refused(t, "no such item locally")
}

func TestStatusReportsBrokenFiles(t *testing.T) {
	e, a, _ := pulled(t)
	e.write("todo/"+a+".md", "---\nid: "+a+"\ntitle: [broken\n---\n")
	e.status().refused(t, "ERROR "+a)
}

func TestStatusDoesNotRemoveLeftoverTempFiles(t *testing.T) {
	e, _, _ := pulled(t)
	e.write("todo/.EX-1.md.tmp", "partial")
	e.status().ok(t)
	if !e.exists("todo/.EX-1.md.tmp") {
		t.Error("status deleted a file")
	}
	e.pull().ok(t)
	if e.exists("todo/.EX-1.md.tmp") {
		t.Error("a real run left the .tmp file")
	}
}
