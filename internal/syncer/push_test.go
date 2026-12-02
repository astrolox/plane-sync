package syncer

import (
	"slices"
	"strings"
	"testing"

	"github.com/astrolox/plane-sync/internal/item"
)

// pulled returns an environment with two items pulled.
func pulled(t *testing.T) (*env, string, string) {
	t.Helper()
	e := newEnv(t)
	a, b := e.seedTwo()
	e.pull().ok(t)
	e.fp.reset()
	return e, a, b
}

// clean fails unless a sync now finds nothing to do: no writes, no output.
func (e *env) clean(t *testing.T) {
	t.Helper()
	e.fp.reset()
	r := e.sync().ok(t)
	if strings.TrimSpace(r.out) != "" || strings.TrimSpace(r.err) != "" {
		t.Errorf("sync was not quiet:\nstdout: %s\nstderr: %s", r.out, r.err)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("sync wrote: %v", methods(w))
	}
	if s := e.status().ok(t); !strings.Contains(s.out, "no local changes") {
		t.Errorf("status: %s", s.out)
	}
}

func TestPushSendsOnlyTheChangedField(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "A better title" })

	r := e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 1 || w[0].Method != "PATCH" || len(w[0].Body) != 1 || w[0].Body["name"] != "A better title" {
		t.Fatalf("writes = %+v", w)
	}
	if got := e.fp.get(a).Name; got != "A better title" {
		t.Errorf("server name = %q", got)
	}
	if !strings.Contains(r.out, "push "+a) {
		t.Errorf("output: %s", r.out)
	}
	e.clean(t)
}

func TestPushEveryField(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.State = "In Progress"
		it.Priority = "low"
		it.Labels = []string{"cli", "docs"}
		it.Assignees = []string{"joe"}
		it.StartDate = "2026-11-20"
		it.TargetDate = "2026-12-05"
		it.Description = "New text\n\n- one\n- two"
	})

	e.push().ok(t)

	srv := e.fp.get(a)
	if srv.State != e.fp.stateID("In Progress") || srv.Priority != "low" || srv.Start != "2026-11-20" || srv.Target != "2026-12-05" {
		t.Errorf("server = %+v", srv)
	}
	if !slices.Equal(srv.Labels, []string{e.fp.labelID("cli"), e.fp.labelID("docs")}) ||
		!slices.Equal(srv.Assignees, []string{e.fp.memberID("joe")}) {
		t.Errorf("labels/assignees = %v %v", srv.Labels, srv.Assignees)
	}
	if !strings.Contains(srv.Desc, "<p>New text</p>") || !strings.Contains(srv.Desc, "<li>two</li>") {
		t.Errorf("description html = %q", srv.Desc)
	}
	if !e.exists("in-progress/" + a + ".md") {
		t.Errorf("file not moved to match its state. %s", e.tree())
	}
	// What was sent reads back the same: nothing is left to sync.
	e.clean(t)
}

func TestPushClearsOptionalFields(t *testing.T) {
	e := newEnv(t)
	parent := e.fp.seed("Parent", "Todo", nil)
	parentID := e.fp.get(parent).ID
	a := e.fp.seed("Child", "Todo", func(it *fItem) {
		it.Parent, it.Start, it.Target = parentID, "2026-11-20", "2026-12-05"
	})
	e.pull().ok(t)
	e.fp.reset()
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Parent, it.StartDate, it.TargetDate = "", "", "" })

	e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 1 {
		t.Fatalf("writes = %v", methods(w))
	}
	for _, k := range []string{"parent", "start_date", "target_date"} {
		if v, present := w[0].Body[k]; !present || v != nil {
			t.Errorf("%s = %v (present %v), want an explicit null", k, v, present)
		}
	}
	srv := e.fp.get(a)
	if srv.Parent != "" || srv.Start != "" || srv.Target != "" {
		t.Errorf("server = %+v", srv)
	}
	e.clean(t)
}

func TestPushSetsParent(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Parent = b })
	e.push().ok(t)
	if got := e.fp.get(a).Parent; got != e.fp.get(b).ID {
		t.Errorf("parent = %q", got)
	}
	e.clean(t)
}

func TestPushRefusesBadValuesAndSendsNothing(t *testing.T) {
	cases := map[string]struct {
		edit func(it *item.Item)
		want string
	}{
		"unknown state":    {func(it *item.Item) { it.State = "Nonexistent" }, "unknown state"},
		"unknown label":    {func(it *item.Item) { it.Labels = []string{"bug", "nope"} }, "unknown label"},
		"unknown assignee": {func(it *item.Item) { it.Assignees = []string{"nobody"} }, "unknown user"},
		"unknown module":   {func(it *item.Item) { it.Modules = []string{"Gamma"} }, "unknown module"},
		"empty title":      {func(it *item.Item) { it.Title = "  " }, "title is empty"},
		"empty state":      {func(it *item.Item) { it.State = "" }, "state is empty"},
		"bad priority":     {func(it *item.Item) { it.Priority = "critical" }, "unknown priority"},
		"unknown parent":   {func(it *item.Item) { it.Parent = "EX-404" }, "unknown item"},
		"self relation":    {func(it *item.Item) { it.SetRelation("relates_to", it.ID, true) }, "itself"},
		"empty comment":    {func(it *item.Item) { it.Comments = append(it.Comments, item.Comment{Heading: "new"}) }, "empty"},
		"unknown comment": {func(it *item.Item) {
			it.Comments = append(it.Comments, item.Comment{ID: "c-abcdef", Heading: "2026-01-01 00:00 · jane · c-abcdef", Body: "y"})
		}, "not one this item had"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, a, _ := pulled(t)
			e.editItem("todo/"+a+".md", c.edit)
			// The tool files an item by what it says, even when it refuses to send it.
			before := e.read(e.find(a + ".md"))

			e.push().refused(t, c.want)

			if w := e.fp.writes(); len(w) != 0 {
				t.Errorf("something was sent: %v", methods(w))
			}
			if e.read(e.find(a+".md")) != before {
				t.Error("the file was rewritten")
			}
			// The edit is still a local change, and the same refusal repeats.
			if s := e.status().ok(t); !strings.Contains(s.out, "changed") {
				t.Errorf("status: %s", s.out)
			}
		})
	}
}

func TestPushNamedItemOnly(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "A2" })
	e.editItem("done/"+b+".md", func(it *item.Item) { it.Title = "B2" })

	e.push(a).ok(t)

	if e.fp.get(a).Name != "A2" || e.fp.get(b).Name != "Second item" {
		t.Errorf("names = %q %q", e.fp.get(a).Name, e.fp.get(b).Name)
	}
}

func TestPushWithoutChangesSendsNothing(t *testing.T) {
	e, _, _ := pulled(t)
	r := e.push().ok(t)
	if len(e.fp.writes()) != 0 || strings.TrimSpace(r.out) != "" {
		t.Errorf("writes %v, output %q", methods(e.fp.writes()), r.out)
	}
}

func TestPushLeavesRemoteOnlyChangesAlone(t *testing.T) {
	e, a, _ := pulled(t)
	e.fp.edit(a, func(it *fItem) { it.Name = "Upstream" })
	e.push().ok(t)
	if got := e.parse("todo/" + a + ".md").Title; got != "First item" {
		t.Errorf("push modified the file: %q", got)
	}
	if len(e.fp.writes()) != 0 {
		t.Error("push wrote")
	}
	e.pull().ok(t)
	if got := e.parse("todo/" + a + ".md").Title; got != "Upstream" {
		t.Errorf("pull did not get it: %q", got)
	}
}

func TestPushRefusesChangedItemThatIsArchived(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Edited" })
	e.fp.archive(a)
	e.push().refused(t, "changed locally but deleted or archived")
	if len(e.fp.writes()) != 0 {
		t.Error("something was sent")
	}
	if !e.exists("todo/" + a + ".md") {
		t.Error("file removed by a push")
	}
}

// --- modules ---

func TestPushModules(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Modular", "Todo", func(it *fItem) { it.Modules = []string{e.fp.moduleID("Alpha")} })
	e.pull().ok(t)
	if m := e.parse("todo/" + a + ".md").Modules; !slices.Equal(m, []string{"Alpha"}) {
		t.Fatalf("modules = %v", m)
	}
	e.fp.reset()

	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Modules = []string{"Beta"} })
	e.push().ok(t)

	if got := e.fp.get(a).Modules; !slices.Equal(got, []string{e.fp.moduleID("Beta")}) {
		t.Errorf("server modules = %v", got)
	}
	w := methods(e.fp.writes())
	if len(w) != 2 || !strings.HasPrefix(w[0], "POST") || !strings.HasPrefix(w[1], "DELETE") {
		t.Errorf("writes = %v", w)
	}
	e.clean(t)
}

// --- comments ---

func TestPushNewCommentGetsAnIDInTheFile(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Comments = append(it.Comments, item.Comment{Heading: item.NewHeading, Body: "Hello **world**"})
	})

	e.push().ok(t)

	srv := e.fp.get(a)
	if len(srv.Comments) != 1 || srv.Comments[0].HTML != "<p>Hello <strong>world</strong></p>" {
		t.Fatalf("server comments = %+v", srv.Comments)
	}
	it := e.parse("todo/" + a + ".md")
	if len(it.Comments) != 1 {
		t.Fatalf("file comments = %+v", it.Comments)
	}
	c := it.Comments[0]
	if c.ID == "" || c.Heading == item.NewHeading || !strings.HasSuffix(c.Heading, c.ID) || !strings.Contains(c.Heading, "jane") {
		t.Errorf("comment = %+v", c)
	}
	if c.Body != "Hello **world**" {
		t.Errorf("body = %q", c.Body)
	}
	e.clean(t)
}

func TestPushEditedComment(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Has a comment", "Todo", nil)
	e.fp.edit(a, func(it *fItem) {
		it.Comments = []*fComment{{ID: uuidFor("c", 1), HTML: "<p>old</p>", Actor: e.fp.memberID("jane"), Created: it.Created, Updated: it.Created}}
	})
	e.pull().ok(t)
	e.fp.reset()
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Comments[0].Body = "new text" })

	e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 1 || w[0].Method != "PATCH" || !strings.HasSuffix(w[0].Path, "/comments/"+uuidFor("c", 1)+"/") {
		t.Fatalf("writes = %+v", w)
	}
	if got := e.fp.get(a).Comments[0].HTML; got != "<p>new text</p>" {
		t.Errorf("server html = %q", got)
	}
	e.clean(t)
}

func TestCommentsAreNeverDeleted(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Has a comment", "Todo", nil)
	e.fp.edit(a, func(it *fItem) {
		it.Comments = []*fComment{{ID: uuidFor("c", 1), HTML: "<p>keep me</p>", Actor: e.fp.memberID("jane"), Created: it.Created, Updated: it.Created}}
	})
	e.pull().ok(t)
	e.fp.reset()
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Retitled"; it.Comments = nil })

	r := e.push().ok(t)

	if !strings.Contains(r.out, "put back") {
		t.Errorf("no notice: %s", r.out)
	}
	if it := e.parse("todo/" + a + ".md"); len(it.Comments) != 1 || it.Comments[0].Body != "keep me" {
		t.Errorf("comments = %+v", it.Comments)
	}
	for _, c := range e.fp.writes() {
		if c.Method == "DELETE" {
			t.Errorf("a delete was sent: %+v", c)
		}
	}
	e.clean(t)
}

func TestCommentHeadingsAreNotEditable(t *testing.T) {
	e := newEnv(t)
	a := e.fp.seed("Has a comment", "Todo", nil)
	e.fp.edit(a, func(it *fItem) {
		it.Comments = []*fComment{{ID: uuidFor("c", 1), HTML: "<p>text</p>", Actor: e.fp.memberID("jane"), Created: it.Created, Updated: it.Created}}
	})
	e.pull().ok(t)
	orig := e.parse("todo/" + a + ".md").Comments[0]
	e.fp.reset()
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Title = "Retitled"
		it.Comments[0].Heading = it.Comments[0].Heading + " (edited by me)"
	})
	// The heading carries the comment's id, so an edit that keeps the id is still read.
	e.push().ok(t)
	if got := e.parse("todo/" + a + ".md").Comments[0].Heading; got != orig.Heading {
		t.Errorf("heading = %q, want %q", got, orig.Heading)
	}
}

// --- relations ---

func TestPushRelationUpdatesBothFilesWithoutConflict(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, true) })

	r := e.push().ok(t)

	if !strings.Contains(r.out, "update relations in") {
		t.Errorf("the other file was not updated: %s", r.out)
	}
	if got := e.parse("done/" + b + ".md"); !got.HasRelation("blocking", a) {
		t.Errorf("EX-2 relations = %v", got.Relations)
	}
	w := e.fp.writes()
	if len(w) != 1 || !strings.HasSuffix(w[0].Path, "/relations/") || w[0].Body["relation_type"] != "blocked_by" {
		t.Fatalf("writes = %+v", w)
	}
	aS, bS := e.fp.get(a), e.fp.get(b)
	if !slices.Equal(aS.Rel["blocked_by"], []string{bS.ID}) || !slices.Equal(bS.Rel["blocking"], []string{aS.ID}) {
		t.Errorf("server relations: %v / %v", aS.Rel, bS.Rel)
	}
	e.clean(t)
}

func TestPushRemovingRelationUpdatesBothFiles(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, true) })
	e.push().ok(t)
	e.fp.reset()

	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, false) })
	e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 1 || !strings.HasSuffix(w[0].Path, "/relations/remove/") {
		t.Fatalf("writes = %+v", w)
	}
	if got := e.parse("done/" + b + ".md"); got.HasRelation("blocking", a) {
		t.Errorf("EX-2 still has the relation: %v", got.Relations)
	}
	e.clean(t)
}

func TestPushChangingRelationType(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, true) })
	e.push().ok(t)
	e.fp.reset()

	// The API removes everything between two items at once, so the new type is added again.
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.SetRelation("blocked_by", b, false)
		it.SetRelation("relates_to", b, true)
	})
	e.push().ok(t)

	w := methods(e.fp.writes())
	if len(w) != 2 || !strings.HasSuffix(w[0], "/relations/remove/") || !strings.HasSuffix(w[1], "/relations/") {
		t.Fatalf("writes = %v", w)
	}
	aS, bS := e.fp.get(a), e.fp.get(b)
	if len(aS.Rel["blocked_by"]) != 0 || len(aS.Rel["relates_to"]) != 1 || len(bS.Rel["blocking"]) != 0 || len(bS.Rel["relates_to"]) != 1 {
		t.Errorf("server relations: %v / %v", aS.Rel, bS.Rel)
	}
	e.clean(t)
}

// --- new items ---

func newItemFile(t *testing.T, it *item.Item) string { t.Helper(); return string(item.Render(it)) }

func TestPushCreatesNewItemAndRenamesFile(t *testing.T) {
	e, _, _ := pulled(t)
	e.write("inbox/draft.md", newItemFile(t, &item.Item{
		Title: "Brand new", State: "Todo", Priority: "low", Labels: []string{"cli"}, Modules: []string{"Alpha"},
		Description: "New body",
		Comments:    []item.Comment{{Heading: item.NewHeading, Body: "first words"}},
	}))

	r := e.push().ok(t)

	if !strings.Contains(r.out, "created from") {
		t.Errorf("output: %s", r.out)
	}
	if e.exists("inbox/draft.md") || e.exists("inbox") {
		t.Errorf("draft left behind. %s", e.tree())
	}
	it := e.parse("todo/EX-3.md")
	if it.ID != "EX-3" || it.Title != "Brand new" || it.Description != "New body" ||
		!slices.Equal(it.Modules, []string{"Alpha"}) || len(it.Comments) != 1 || it.Comments[0].ID == "" {
		t.Errorf("new file = %+v", it)
	}
	srv := e.fp.get("EX-3")
	if srv.Name != "Brand new" || srv.Priority != "low" || !slices.Equal(srv.Labels, []string{e.fp.labelID("cli")}) ||
		!slices.Equal(srv.Modules, []string{e.fp.moduleID("Alpha")}) || len(srv.Comments) != 1 {
		t.Errorf("server item = %+v", srv)
	}
	if e.row("EX-3") == nil {
		t.Error("no row")
	}
	e.clean(t)
}

func TestPushNewItemWithoutStateTakesServerDefault(t *testing.T) {
	e, _, _ := pulled(t)
	e.write("draft.md", newItemFile(t, &item.Item{Title: "No state given"}))
	e.push().ok(t)
	it := e.parse("backlog/EX-3.md")
	if it.State != "Backlog" || it.Priority != "none" {
		t.Errorf("item = %+v", it)
	}
	e.clean(t)
}

func TestPushNewItemWithRelationsAndParent(t *testing.T) {
	e, a, _ := pulled(t)
	e.write("draft.md", newItemFile(t, &item.Item{
		Title: "Child", State: "Todo", Parent: a,
		Relations: map[string][]string{"blocked_by": {a}},
	}))

	e.push().ok(t)

	srv := e.fp.get("EX-3")
	if srv.Parent != e.fp.get(a).ID || len(srv.Rel["blocked_by"]) != 1 {
		t.Errorf("server item = %+v", srv)
	}
	// The existing item's file learns about the new relation.
	if !e.parse("todo/"+a+".md").HasRelation("blocking", "EX-3") {
		t.Error("EX-1 does not list EX-3 as blocking")
	}
	e.clean(t)
}

func TestPushNewItemRefusals(t *testing.T) {
	cases := map[string]struct {
		it   item.Item
		want string
	}{
		"other project id":  {item.Item{ID: "OTHER-5", Title: "x", State: "Todo"}, "belongs to another project"},
		"unknown label":     {item.Item{Title: "x", State: "Todo", Labels: []string{"nope"}}, "unknown label"},
		"unknown state":     {item.Item{Title: "x", State: "Nope"}, "unknown state"},
		"empty title":       {item.Item{Title: " ", State: "Todo"}, "title is empty"},
		"existing comment":  {item.Item{Title: "x", State: "Todo", Comments: []item.Comment{{ID: "c-abcdef", Heading: "2026-01-01 00:00 · jane · c-abcdef", Body: "b"}}}, "existing comment"},
		"empty new comment": {item.Item{Title: "x", State: "Todo", Comments: []item.Comment{{Heading: "new"}}}, "empty"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, _, _ := pulled(t)
			e.write("draft.md", newItemFile(t, &c.it))
			e.push().refused(t, c.want)
			if w := e.fp.writes(); len(w) != 0 {
				t.Errorf("sent: %v", methods(w))
			}
			name := "draft.md"
			if c.it.ID != "" {
				name = c.it.ID + ".md" // a file that has an id is named by it
			}
			if e.read(e.find(name)) == "" {
				t.Error("draft is empty")
			}
		})
	}
}

func TestPushNewItemRetryDoesNotDuplicate(t *testing.T) {
	e, _, _ := pulled(t)
	e.write("draft.md", newItemFile(t, &item.Item{
		Title: "Fragile", State: "Todo", Modules: []string{"Alpha"},
	}))
	// The create succeeds; the module write fails.
	e.fp.failWrites(func(method, path string) int {
		if strings.Contains(path, "module-issues") {
			return 500
		}
		return 0
	})
	e.push().refused(t, "ERROR")
	if len(e.fp.items) != 3 {
		t.Fatalf("items on server = %d", len(e.fp.items))
	}
	// The id was written down first, so a retry updates rather than creates.
	if !e.exists("todo/EX-3.md") {
		t.Fatalf("file has no id. %s", e.tree())
	}
	e.fp.failWrites(nil)
	e.fp.reset()
	e.push().ok(t)
	if len(e.fp.items) != 3 {
		t.Errorf("items on server = %d after retry", len(e.fp.items))
	}
	if got := e.fp.get("EX-3").Modules; len(got) != 1 {
		t.Errorf("module not added on retry: %v", got)
	}
	e.clean(t)
}

func TestDryRunPushWritesNothing(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Title = "Dry title"
		it.Comments = append(it.Comments, item.Comment{Heading: "new", Body: "dry comment"})
	})
	e.write("draft.md", newItemFile(t, &item.Item{Title: "Dry new", State: "Todo"}))
	before := e.read("todo/" + a + ".md")
	rowBefore := *e.row(a)

	r := e.run(opts{dry: true}, Push).ok(t)

	if !strings.Contains(r.out, "would: PATCH") || !strings.Contains(r.out, "would: POST") {
		t.Errorf("output: %s", r.out)
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("dry run sent %v", methods(w))
	}
	if e.read("todo/"+a+".md") != before || !e.exists("draft.md") {
		t.Error("dry run changed files")
	}
	if *e.row(a) != rowBefore {
		t.Error("dry run changed meta.db")
	}
	// The real push afterwards still has everything to do.
	e.push().ok(t)
	if e.fp.get(a).Name != "Dry title" || len(e.fp.items) != 3 {
		t.Error("real push after dry run did not complete")
	}
}

func TestPartialPushRecordsWhatArrived(t *testing.T) {
	e, a, _ := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.Title = "Retitled"
		it.Comments = append(it.Comments, item.Comment{Heading: "new", Body: "late comment"})
	})
	e.fp.failWrites(func(method, path string) int {
		if method == "POST" && strings.HasSuffix(path, "/comments/") {
			return 500
		}
		return 0
	})

	e.push().refused(t, "partly pushed (1 of 2 writes)")

	if e.fp.get(a).Name != "Retitled" || len(e.fp.get(a).Comments) != 0 {
		t.Errorf("server = %+v", e.fp.get(a))
	}
	// The title is synced; the comment is still a local change.
	if s := e.status().ok(t); !strings.Contains(s.out, "changed") {
		t.Errorf("status: %s", s.out)
	}
	e.fp.failWrites(nil)
	e.fp.reset()

	e.push().ok(t)

	w := methods(e.fp.writes())
	if len(w) != 1 || !strings.Contains(w[0], "comments") {
		t.Errorf("retry wrote %v, want only the comment", w)
	}
	e.clean(t)
}

func TestSyncPushesOneItemAndPullsAnother(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Title = "Local A" })
	e.fp.edit(b, func(it *fItem) { it.Name = "Remote B" })

	e.sync().ok(t)

	if e.fp.get(a).Name != "Local A" {
		t.Error("local change not pushed")
	}
	if got := e.parse("done/" + b + ".md").Title; got != "Remote B" {
		t.Errorf("remote change not pulled: %q", got)
	}
	e.clean(t)
}

func TestSyncOnAnEmptyProject(t *testing.T) {
	e := newEnv(t)
	e.sync().ok(t)
}

func TestLongDescriptionRoundTrips(t *testing.T) {
	e, a, _ := pulled(t)
	desc := "# Heading in body\n\nParagraph with `code` and a [link](https://example.com).\n\n" +
		"1. one\n2. two\n\n```go\nfunc main() {}\n```\n\n> quoted\n\n| a | b |\n|---|---|\n| 1 | 2 |"
	e.editItem("todo/"+a+".md", func(it *item.Item) { it.Description = desc })
	e.push().ok(t)
	e.clean(t) // the server's rendering reads back as the same file
}
