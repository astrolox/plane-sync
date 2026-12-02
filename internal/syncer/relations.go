package syncer

import (
	"context"
	"fmt"
	"strings"

	"github.com/astrolox/plane-sync/internal/item"
)

type relationEdit struct {
	typ, other string
	present    bool
}

// FixRelationships makes relations agree across local files. It returns the
// items it refused because the two files disagree. It makes no API calls.
func (s *Session) FixRelationships(ctx context.Context) (map[string]bool, error) {
	// Work from the files and base copies as they were before any edits.
	current, base := map[string]*item.Item{}, map[string]*item.Item{}
	for _, id := range s.local.ids() {
		f := s.local.byID[id]
		row := s.rows[id]
		if f.err != nil || row == nil {
			continue
		}
		b, err := item.Parse([]byte(row.Base))
		if err != nil {
			s.refuse("REFUSED "+id+": its base copy in meta.db does not parse: "+err.Error(), "")
			continue
		}
		current[id], base[id] = f.it.Clone(), b
	}

	refused := map[string]bool{}
	reported := map[string]bool{}
	edits := map[string][]relationEdit{}
	for _, a := range s.local.ids() {
		if current[a] == nil {
			continue
		}
		for _, typ := range item.RelationTypes {
			var changes []relationEdit
			for _, b := range current[a].Relations[typ] {
				if !base[a].HasRelation(typ, b) {
					changes = append(changes, relationEdit{typ, b, true})
				}
			}
			for _, b := range base[a].Relations[typ] {
				if !current[a].HasRelation(typ, b) {
					changes = append(changes, relationEdit{typ, b, false})
				}
			}
			for _, c := range changes {
				b, inv := c.other, item.Inverse[typ]
				if current[b] == nil || b == a {
					continue // no local file: the server keeps both sides consistent
				}
				now, was := current[b].HasRelation(inv, a), base[b].HasRelation(inv, a)
				switch {
				case now == c.present: // both agree already
				case now == was:
					edits[b] = append(edits[b], relationEdit{inv, a, c.present})
				default:
					key := a + " " + typ + " " + b
					if reported[b+" "+inv+" "+a] || reported[key] {
						continue
					}
					reported[key] = true
					refused[a], refused[b] = true, true
					verb := map[bool]string{true: "adds", false: "removes"}
					s.refuse(fmt.Sprintf("REFUSED %s and %s: their files disagree about a relation", a, b),
						fmt.Sprintf("  %s %s %q: [%s]\n  %s %s %q: [%s]\n  Edit the two files so that they agree.",
							a, verb[c.present], typ, b, b, verb[now], inv, a))
				}
			}
		}
	}
	for _, id := range s.local.ids() {
		if len(edits[id]) == 0 || refused[id] {
			continue
		}
		if err := s.editRelations(s.local.byID[id], edits[id]); err != nil {
			return nil, err
		}
	}
	return refused, ctx.Err()
}

func (s *Session) editRelations(f *file, edits []relationEdit) error {
	if _, err := s.reread(f); err != nil {
		return err
	}
	if f.err != nil {
		return fmt.Errorf("%s: %w", f.path, f.err)
	}
	it := f.it.Clone()
	var what []string
	for _, e := range edits {
		if it.HasRelation(e.typ, e.other) == e.present {
			continue
		}
		it.SetRelation(e.typ, e.other, e.present)
		sign := map[bool]string{true: "+", false: "-"}[e.present]
		what = append(what, fmt.Sprintf("%s%s %s", sign, e.typ, e.other))
	}
	if len(what) == 0 {
		return nil
	}
	s.did("update relations in %s: %s", f.path, strings.Join(what, ", "))
	return s.writeItem(f, item.Render(it))
}
