package syncer

import (
	"fmt"
	"slices"

	"github.com/astrolox/plane-sync/internal/diff"
	"github.com/astrolox/plane-sync/internal/item"
)

// Status reports local changes. It makes no API calls and changes nothing.
func (s *Session) Status(wanted []string, showDiff bool) error {
	all := map[string]bool{}
	for id := range s.rows {
		all[id] = true
	}
	for id := range s.local.byID {
		all[id] = true
	}
	var ids []string
	if len(wanted) > 0 {
		for _, id := range wanted {
			if !all[id] {
				s.refuse("ERROR "+id+": no such item locally", "")
				continue
			}
			ids = append(ids, id)
		}
		showDiff = true
	} else {
		for id := range all {
			ids = append(ids, id)
		}
	}
	item.SortIdentifiers(ids)
	ids = slices.Compact(ids)

	count := 0
	line := func(state, id, path, note string) {
		count++
		s.say("%-9s %-12s %s%s", state, id, path, note)
	}
	for _, id := range ids {
		row, f := s.rows[id], s.local.byID[id]
		conflict := s.local.remotes[id] != ""
		note := ""
		if conflict {
			note = fmt.Sprintf("  (conflict: merge %s, then plane-sync resolve %s)", s.local.remotes[id], id)
		}
		switch {
		case f != nil && f.err != nil:
			s.refuse(fmt.Sprintf("ERROR %s: %s: %v", id, f.path, f.err), "")
		case f == nil:
			line("deleted", id, "", note)
		case row == nil:
			line("new", id, f.path, note)
			if showDiff {
				fmt.Fprint(s.Out, diff.Unified("(none)", "local", "", string(f.data)))
			}
		case hashOf(f.data) != row.LocalHash:
			line("changed", id, f.path, note)
			if showDiff {
				fmt.Fprint(s.Out, diff.Unified("base", "local", row.Base, string(f.data)))
			}
		case conflict:
			line("conflict", id, f.path, note)
		case len(wanted) > 0:
			line("unchanged", id, f.path, "")
		}
	}
	if len(wanted) == 0 {
		for _, f := range s.local.noID {
			if f.err != nil {
				s.refuse(fmt.Sprintf("ERROR %s: %v", f.path, f.err), "")
				continue
			}
			line("new", "-", f.path, "")
			if showDiff {
				fmt.Fprint(s.Out, diff.Unified("(none)", "local", "", string(f.data)))
			}
		}
	}
	if count == 0 && len(s.problems) == 0 {
		s.say("no local changes")
	}
	return nil
}
