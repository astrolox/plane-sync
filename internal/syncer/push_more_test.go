package syncer

import (
	"strings"
	"testing"

	"github.com/astrolox/plane-sync/internal/item"
)

// itemWithComment returns a pulled environment where EX-1 has one comment.
func itemWithComment(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t)
	a := e.fp.seed("Has a comment", "Todo", nil)
	e.fp.edit(a, func(it *fItem) {
		it.Comments = []*fComment{{ID: uuidFor("c", 1), HTML: "<p>old</p>", Actor: e.fp.memberID("jane"), Created: it.Created, Updated: it.Created}}
	})
	e.pull().ok(t)
	e.fp.reset()
	return e, a
}

// SPEC "Item file format": a comment id used twice, and one the item did not
// have at the last sync, are errors, and nothing is sent for the item.
func TestPushRefusesBadCommentIDs(t *testing.T) {
	cases := map[string]struct {
		edit func(it *item.Item)
		want string
	}{
		"id used twice": {func(it *item.Item) { it.Comments = append(it.Comments, it.Comments[0]) }, "appears twice"},
		"id not at the last sync": {func(it *item.Item) {
			it.Comments = append(it.Comments, item.Comment{ID: "c-ffffff", Heading: "2026-01-01 00:00 · jane · c-ffffff", Body: "invented"})
		}, "not one this item had"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, a := itemWithComment(t)
			e.editItem("todo/"+a+".md", func(it *item.Item) {
				it.Title = "Also retitled"
				c.edit(it)
			})

			e.push().refused(t, c.want)

			if w := e.fp.writes(); len(w) != 0 {
				t.Errorf("sent: %v", methods(w))
			}
			if got := e.fp.get(a).Name; got != "Has a comment" {
				t.Errorf("server name = %q: part of a refused item was sent", got)
			}
			if got := e.parse("todo/" + a + ".md").Title; got != "Also retitled" {
				t.Errorf("the local edit was lost: %q", got)
			}
		})
	}
}

// SPEC "push": Plane removes every relation between two items in one call, so
// the relations between the pair that are still wanted are added again.
func TestPushRemovingOneOfTwoRelationsAddsTheOtherBack(t *testing.T) {
	e, a, b := pulled(t)
	e.editItem("todo/"+a+".md", func(it *item.Item) {
		it.SetRelation("blocked_by", b, true)
		it.SetRelation("relates_to", b, true)
	})
	e.push().ok(t)
	e.fp.reset()

	e.editItem("todo/"+a+".md", func(it *item.Item) { it.SetRelation("blocked_by", b, false) })
	e.push().ok(t)

	w := e.fp.writes()
	if len(w) != 2 || !strings.HasSuffix(w[0].Path, "/relations/remove/") || !strings.HasSuffix(w[1].Path, "/relations/") {
		t.Fatalf("writes = %v, want a remove then an add", methods(w))
	}
	if w[1].Body["relation_type"] != "relates_to" {
		t.Errorf("re-added %v, want relates_to", w[1].Body)
	}
	aS, bS := e.fp.get(a), e.fp.get(b)
	if len(aS.Rel["blocked_by"]) != 0 || len(bS.Rel["blocking"]) != 0 {
		t.Errorf("blocked_by was not removed: %v / %v", aS.Rel, bS.Rel)
	}
	if len(aS.Rel["relates_to"]) != 1 || len(bS.Rel["relates_to"]) != 1 {
		t.Errorf("relates_to was lost: %v / %v", aS.Rel, bS.Rel)
	}
	e.clean(t)
}

// SPEC "pull" and "sync": an item changed locally but deleted or archived on
// Plane is refused; sync never forces.
func TestSyncRefusesLocallyChangedItemArchivedOnPlane(t *testing.T) {
	e, _, b := pulled(t)
	e.editItem("done/"+b+".md", func(it *item.Item) { it.Title = "Mine" })
	e.fp.archive(b)

	e.sync().refused(t, "changed locally but deleted or archived")

	if got := e.parse("done/" + b + ".md").Title; got != "Mine" {
		t.Errorf("file damaged: %q", got)
	}
	if e.row(b) == nil {
		t.Error("row was dropped")
	}
	if w := e.fp.writes(); len(w) != 0 {
		t.Errorf("sent: %v", methods(w))
	}
}
