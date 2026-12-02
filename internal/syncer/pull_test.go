package syncer

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/astrolox/plane-sync/internal/item"
)

func TestFirstPullCreatesFilesInLayoutDirectories(t *testing.T) {
	e := newEnv(t)
	a, b := e.seedTwo()

	e.pull().ok(t)

	first := e.parse("todo/" + a + ".md")
	if first.ID != a || first.Title != "First item" || first.State != "Todo" || first.Priority != "high" {
		t.Errorf("first = %+v", first)
	}
	if !slices.Equal(first.Labels, []string{"bug"}) || !slices.Equal(first.Assignees, []string{"jane"}) {
		t.Errorf("labels/assignees = %v %v", first.Labels, first.Assignees)
	}
	if first.Description != "First description" {
		t.Errorf("description = %q", first.Description)
	}
	second := e.parse("done/" + b + ".md")
	if second.Title != "Second item" || second.State != "Done" || second.Priority != "none" {
		t.Errorf("second = %+v", second)
	}
	if n := e.rowCount(); n != 2 {
		t.Errorf("rows = %d", n)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("a pull wrote to the server: %v", methods(w))
	}
}

func TestSecondPullChangesNothing(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	before := e.read("todo/" + a + ".md")

	r := e.pull().ok(t)

	if strings.TrimSpace(r.out) != "" || strings.TrimSpace(r.err) != "" {
		t.Errorf("second pull reported something:\nstdout: %s\nstderr: %s", r.out, r.err)
	}
	if e.read("todo/"+a+".md") != before {
		t.Error("file changed")
	}
}

func TestPullIsSelfConsistent(t *testing.T) {
	// What a pull writes is exactly what the next status sees as unchanged.
	e := newEnv(t)
	e.seedTwo()
	e.pull().ok(t)
	r := e.status().ok(t)
	if !strings.Contains(r.out, "no local changes") {
		t.Errorf("status after pull: %s", r.out)
	}
	if e.fp.requestCount() > 20 { // only the pull's own reads
		t.Errorf("requests = %d", e.fp.requestCount())
	}
}

func TestPullAppliesRemoteChangeAndMovesFile(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)

	e.fp.edit(a, func(it *fItem) {
		it.Name = "Renamed upstream"
		it.State = e.fp.stateID("In Progress")
		it.Labels = []string{e.fp.labelID("bug"), e.fp.labelID("cli")}
	})
	e.pull().ok(t)

	if e.exists("todo/" + a + ".md") {
		t.Error("old file is still in todo/")
	}
	it := e.parse("in-progress/" + a + ".md")
	if it.Title != "Renamed upstream" || it.State != "In Progress" || !slices.Equal(it.Labels, []string{"bug", "cli"}) {
		t.Errorf("item = %+v", it)
	}
	if e.exists("todo") {
		t.Error("the emptied todo/ directory was not removed")
	}
}

func TestPullLeavesLocalEditsAlone(t *testing.T) {
	e := newEnv(t)
	a, b := e.seedTwo()
	e.pull().ok(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "My local title" })
	e.fp.edit(b, func(it *fItem) { it.Name = "Upstream title" })

	e.pull().ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "My local title" {
		t.Errorf("local edit was overwritten: %q", got)
	}
	if got := e.parse("done/" + b + ".md").Title; got != "Upstream title" {
		t.Errorf("remote change was not pulled: %q", got)
	}
}

func TestPullExplicitItem(t *testing.T) {
	e := newEnv(t)
	a, b := e.seedTwo()
	e.pull().ok(t)
	e.fp.edit(a, func(it *fItem) { it.Name = "A upstream" })
	e.fp.edit(b, func(it *fItem) { it.Name = "B upstream" })

	e.pull(a).ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "A upstream" {
		t.Errorf("named item not pulled: %q", got)
	}
	if got := e.parse("done/" + b + ".md").Title; got != "Second item" {
		t.Errorf("an item that was not named was pulled: %q", got)
	}
}

func TestPullUnknownItem(t *testing.T) {
	e := newEnv(t)
	e.seedTwo()
	e.pull().ok(t)
	e.pull("EX-999").refused(t, "no such item")
}

func TestPullRestoresDeletedFile(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	want := e.read("todo/" + a + ".md")
	e.remove("todo/" + a + ".md")

	e.pull().ok(t)

	if got := e.read("todo/" + a + ".md"); got != want {
		t.Errorf("restored file differs:\n%s\nwant\n%s", got, want)
	}
}

func TestPushDoesNotDeleteOnPlaneWhenFileDeleted(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	e.remove("todo/" + a + ".md")
	e.fp.reset()

	r := e.push().ok(t)

	if !strings.Contains(r.err, "was deleted") {
		t.Errorf("no warning: %s", r.err)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("writes: %v", methods(w))
	}
	if e.exists("todo/" + a + ".md") {
		t.Error("push restored the file; only pull does")
	}
}

func TestPullRemovesFileOfArchivedItem(t *testing.T) {
	e := newEnv(t)
	_, b := e.seedTwo()
	e.pull().ok(t)
	e.fp.archive(b)

	r := e.pull().ok(t)

	if e.exists("done/"+b+".md") || e.exists("done") {
		t.Errorf("file of an archived item remains. %s", e.tree())
	}
	if e.row(b) != nil {
		t.Error("row remains")
	}
	if !strings.Contains(r.out, "deleted or archived") {
		t.Errorf("no report: %s", r.out)
	}
}

func TestPullRefusesToRemoveLocallyChangedArchivedItem(t *testing.T) {
	e := newEnv(t)
	_, b := e.seedTwo()
	e.pull().ok(t)
	e.editItem("done/"+b+".md", func(it *item.Item) { it.Title = "I changed this" })
	e.fp.archive(b)

	e.pull().refused(t, "changed locally but deleted or archived")

	if got := e.parse("done/" + b + ".md").Title; got != "I changed this" {
		t.Errorf("file damaged: %q", got)
	}
	if e.row(b) == nil {
		t.Error("row was dropped")
	}

	// With -f the file goes.
	e.run(opts{force: true}, Pull).ok(t)
	if e.exists("done/" + b + ".md") {
		t.Error("forced pull kept the file")
	}
}

func TestPullFollowsAllLayouts(t *testing.T) {
	cases := map[string]string{
		"status":   "todo",
		"priority": "high",
		"due-date": "2026-12-05",
	}
	for layout, dir := range cases {
		t.Run(layout, func(t *testing.T) {
			e := newEnv(t)
			a := e.fp.seed("Laid out", "Todo", func(it *fItem) { it.Priority = "high"; it.Target = "2026-12-05" })
			e.cfg.Layout = layout
			if err := saveCfg(e); err != nil {
				t.Fatal(err)
			}
			e.pull().ok(t)
			if !e.exists(dir + "/" + a + ".md") {
				t.Errorf("want %s/%s.md. %s", dir, a, e.tree())
			}
		})
	}
}

func TestChangingLayoutReorganisesOnNextRun(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Laid out", "Todo", func(it *fItem) { it.Priority = "urgent" })
	e.pull().ok(t)
	if !e.exists("todo/" + a + ".md") {
		t.Fatal(e.tree())
	}
	e.cfg.Layout = "priority"
	if err := saveCfg(e); err != nil {
		t.Fatal(err)
	}

	r := e.pull().ok(t)

	if !e.exists("urgent/"+a+".md") || e.exists("todo") {
		t.Errorf("not reorganised. %s", e.tree())
	}
	if !strings.Contains(r.out, "move ") {
		t.Errorf("no notice of the move: %s", r.out)
	}
}

func TestFileMovedByHandIsPutBack(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	want := e.read("todo/" + a + ".md")
	e.write("elsewhere/"+a+".md", want)
	e.remove("todo/" + a + ".md")

	e.sync().ok(t)

	if got := e.read("todo/" + a + ".md"); got != want {
		t.Errorf("content changed")
	}
	if e.exists("elsewhere") {
		t.Error("empty directory left behind")
	}
}

func TestOrganiseNeverOverwrites(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	// A file with no id already sits where the item belongs once its state changes.
	e.fp.edit(a, func(it *fItem) { it.State = e.fp.stateID("Done") })
	squatter := "---\ntitle: Someone else's file\nstate: Done\n---\n"
	e.write("done/"+a+".md", squatter)

	r := e.pull().ok(t)

	if got := e.read("done/" + a + ".md"); got != squatter {
		t.Errorf("an existing file was overwritten:\n%s", got)
	}
	if !strings.Contains(r.err, "not moving") {
		t.Errorf("no warning: %q", r.err)
	}
	if !e.exists("todo/" + a + ".md") {
		t.Errorf("the item's own file was lost. %s", e.tree())
	}
}

func TestBrokenFileIsReportedAndOthersStillSync(t *testing.T) {
	e := newEnv(t)
	a, b := e.seedTwo()
	e.pull().ok(t)
	e.write("todo/"+a+".md", "---\nid: "+a+"\ntitle: [broken\n---\n")
	e.fp.edit(b, func(it *fItem) { it.Name = "B upstream" })

	e.pull().refused(t, "ERROR "+a)

	if got := e.parse("done/" + b + ".md").Title; got != "B upstream" {
		t.Errorf("other item was not synced: %q", got)
	}
}

func TestTwoFilesWithSameIDIsAnError(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	e.write("copy/"+a+".md", e.read("todo/"+a+".md"))

	r := e.pull()

	if r.e == nil || !strings.Contains(r.e.Error(), "two item files have id "+a) {
		t.Errorf("err = %v", r.e)
	}
}

func TestIgnoresFilesThatAreNotItems(t *testing.T) {
	e := newEnv(t)
	e.seedTwo()
	e.write("README.md", "# Notes\n\nnot an item\n")
	e.write("notes/ideas.md", "---\nname: no title field\n---\n")
	e.write(".hidden/EX-5.md", "---\ntitle: hidden\n---\n")
	e.pull().ok(t)
	e.push().ok(t)
	if len(e.fp.writes()) != 0 {
		t.Errorf("writes: %v", methods(e.fp.writes()))
	}
}

func TestUnauthorisedStopsTheRun(t *testing.T) {
	e := newEnv(t)
	e.seedTwo()
	e.fp.failAll(401)
	r := e.pull()
	if r.e == nil || r.e == ErrRefused || !strings.Contains(r.e.Error(), "401") {
		t.Errorf("err = %v", r.e)
	}
}

func TestPullRelationsAndModulesAndParent(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Parent", "Todo", nil)
	aID := e.fp.get(a).ID
	b := e.fp.seed("Child", "Todo", func(it *fItem) {
		it.Modules = []string{e.fp.moduleID("Beta"), e.fp.moduleID("Alpha")}
		it.Parent = aID
		it.Start = "2026-11-20"
		it.Target = "2026-12-05"
	})
	bID := e.fp.get(b).ID
	e.fp.edit(a, func(it *fItem) { it.Rel["blocking"] = []string{bID} })
	e.fp.edit(b, func(it *fItem) {
		it.Rel["blocked_by"] = []string{aID}
		it.Rel["relates_to"] = []string{aID}
	})

	e.pull().ok(t)

	child := e.parse("todo/" + b + ".md")
	if child.Parent != a || !slices.Equal(child.Modules, []string{"Alpha", "Beta"}) ||
		child.StartDate != "2026-11-20" || child.TargetDate != "2026-12-05" {
		t.Errorf("child = %+v", child)
	}
	if !child.HasRelation("blocked_by", a) || !child.HasRelation("relates_to", a) {
		t.Errorf("relations = %v", child.Relations)
	}
	if !e.parse("todo/"+a+".md").HasRelation("blocking", b) {
		t.Error("parent lacks blocking relation")
	}
}

func TestPullComments(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Has comments", "Todo", nil)
	e.fp.edit(a, func(it *fItem) {
		c1 := &fComment{ID: uuidFor("c", 1), HTML: "<p>first</p>", Actor: e.fp.memberID("jane"), Created: it.Created.Add(time.Hour), Updated: it.Created}
		c2 := &fComment{ID: uuidFor("c", 2), HTML: "<p>second</p><p>para</p>", Actor: e.fp.memberID("joe"), Created: it.Created.Add(2 * time.Hour), Updated: it.Created}
		it.Comments = []*fComment{c2, c1} // out of order on purpose
	})

	e.pull().ok(t)

	it := e.parse("todo/" + a + ".md")
	if len(it.Comments) != 2 {
		t.Fatalf("comments = %+v", it.Comments)
	}
	if it.Comments[0].Body != "first" || it.Comments[1].Body != "second\n\npara" {
		t.Errorf("bodies = %q %q", it.Comments[0].Body, it.Comments[1].Body)
	}
	if !strings.Contains(it.Comments[0].Heading, "jane") || !strings.HasSuffix(it.Comments[0].Heading, it.Comments[0].ID) ||
		!strings.HasPrefix(it.Comments[0].ID, "c-") {
		t.Errorf("heading = %+v", it.Comments[0])
	}
}

func TestPullUnknownStateNameFails(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Odd", "Todo", func(it *fItem) { it.State = "ffffffff-ffff-4fff-8fff-ffffffffffff" })
	e.pull().refused(t, "ERROR "+a)
}

func TestDryRunPullWritesNothing(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()

	r := e.run(opts{dry: true}, Pull).ok(t)

	if !strings.Contains(r.out, "would: create") {
		t.Errorf("output: %s", r.out)
	}
	if e.exists("todo/"+a+".md") || e.exists("todo") {
		t.Errorf("dry run wrote files. %s", e.tree())
	}
	if e.rowCount() != 0 {
		t.Error("dry run wrote rows")
	}
	if len(e.fp.writes()) != 0 {
		t.Error("dry run wrote to the server")
	}
}

func TestDryRunPullShowsDiffAndChangesNothing(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	before := e.read("todo/" + a + ".md")
	e.fp.edit(a, func(it *fItem) { it.Name = "Upstream" })

	r := e.run(opts{dry: true}, Pull).ok(t)

	if !strings.Contains(r.out, "+title: Upstream") {
		t.Errorf("no diff in output: %s", r.out)
	}
	if e.read("todo/"+a+".md") != before {
		t.Error("file changed on a dry run")
	}
	// A real pull afterwards still sees the change: the dry run recorded nothing.
	e.pull().ok(t)
	if got := e.parse("todo/" + a + ".md").Title; got != "Upstream" {
		t.Errorf("title = %q", got)
	}
}

func TestForcedPullOverwritesLocalEdits(t *testing.T) {
	e := newEnv(t)
	a, _ := e.seedTwo()
	e.pull().ok(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Local scribble" })

	e.run(opts{force: true}, Pull).ok(t)

	if got := e.parse("todo/" + a + ".md").Title; got != "First item" {
		t.Errorf("title = %q", got)
	}
	e.status().ok(t)
}

func TestFileLeftFromInterruptedFirstPull(t *testing.T) {
	e := newEnv(t)
	a, b := e.seedTwo()
	e.pull().ok(t)
	same := e.read("todo/" + a + ".md")
	// Forget both items: files exist but meta.db has no rows.
	dropRows(t, e, a, b)
	e.write("todo/"+a+".md", same)

	// Identical to the server: recorded, not duplicated or refused.
	r := e.pull().ok(t)
	if !strings.Contains(r.out, "record "+a+" as synced") {
		t.Errorf("output: %s", r.out)
	}
	if e.row(a) == nil {
		t.Error("no row")
	}

	// Different from the server: refused, with advice.
	dropRows(t, e, a)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Different" })
	e.pull(a).refused(t, "is not recorded in meta.db")
	if got := e.parse("todo/" + a + ".md").Title; got != "Different" {
		t.Errorf("file overwritten: %q", got)
	}
	// -f takes the server's version.
	e.run(opts{force: true}, Pull, a).ok(t)
	if got := e.parse("todo/" + a + ".md").Title; got != "First item" {
		t.Errorf("title = %q", got)
	}
}
