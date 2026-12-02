package syncer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/astrolox/plane-sync/internal/diff"
	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

// Mode is which directions a run moves changes in.
type Mode struct{ Pull, Push bool }

// The three transferring commands.
var (
	Pull = Mode{Pull: true}
	Push = Mode{Push: true}
	Sync = Mode{Pull: true, Push: true}
)

const echoGrace = 5 * time.Second

type run struct {
	*Session
	mode     Mode
	explicit bool                 // items were named on the command line
	refused  map[string]bool      // refused by the relationship pass
	touched  map[string]time.Time // uuid -> when this run last changed its relations
	// pretend holds, on a dry run, the relation writes not really made, so
	// that the other item's server version reads as it would have.
	pretend map[string][]relationEdit
}

// Run is pull, push or sync over the named items, or over everything.
func (s *Session) Run(ctx context.Context, mode Mode, wanted []string) error {
	r := &run{Session: s, mode: mode, explicit: len(wanted) > 0,
		refused: map[string]bool{}, touched: map[string]time.Time{},
		pretend: map[string][]relationEdit{}}
	if mode.Push {
		refused, err := s.FixRelationships(ctx)
		if err != nil {
			return err
		}
		r.refused = refused
	}
	if err := s.loadStamps(ctx); err != nil {
		return err
	}

	all := map[string]bool{}
	for id := range s.rows {
		all[id] = true
	}
	for id := range s.local.byID {
		all[id] = true
	}
	if mode.Pull {
		for id := range s.remote.stamps {
			all[id] = true
		}
	}
	var ids []string
	if r.explicit {
		for _, id := range wanted {
			if _, onServer := s.remote.stamps[id]; !all[id] && !onServer {
				s.refuse("ERROR "+id+": no such item locally or on the server", "")
				continue
			}
			ids = append(ids, id)
		}
	} else {
		for id := range all {
			ids = append(ids, id)
		}
	}
	item.SortIdentifiers(ids)
	ids = slices.Compact(ids)

	var newFiles []*file
	if mode.Push && !r.explicit {
		newFiles = slices.Clone(s.local.noID)
	}
	prog, expected, err := r.begin(ctx, len(newFiles), ids)
	if err != nil {
		return err
	}

	// New items first, so that later items can refer to them.
	for _, f := range newFiles {
		prog.next(filepath.Base(f.path), work{push: true})
		if err := r.report(ctx, f.path, r.newItem(ctx, f)); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if w, ok := expected[id]; ok {
			prog.next(id, w)
		}
		if err := r.report(ctx, id, r.one(ctx, id)); err != nil {
			return err
		}
	}
	if prog != nil {
		prog.finish()
	}
	return s.organise()
}

// report records an item's failure and carries on, unless the whole run
// cannot continue.
func (r *run) report(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	var api *plane.Error
	if errors.As(err, &api) && (api.Status == http.StatusUnauthorized || api.Status == http.StatusForbidden) {
		return err
	}
	r.refuse(fmt.Sprintf("ERROR %s: %v", what, err), "")
	return nil
}

func after(a, b string) bool {
	x, errX := time.Parse(time.RFC3339Nano, a)
	y, errY := time.Parse(time.RFC3339Nano, b)
	if errX != nil || errY != nil {
		return a != b
	}
	return x.After(y)
}

// remotelyChanged reports whether someone else changed the item since the
// last sync. The echo of our own push is recorded as seen.
func (r *run) remotelyChanged(ctx context.Context, row *store.Row, stamp string) (bool, error) {
	if !after(stamp, row.Seen) {
		return false, nil
	}
	if changedOnPlane(row, stamp) {
		return true, nil
	}
	row.Seen = stamp
	return false, r.putRow(ctx, row)
}

// changedOnPlane reports whether stamp shows a change that is neither seen
// already nor the echo of our own push.
func changedOnPlane(row *store.Row, stamp string) bool {
	if !after(stamp, row.Seen) {
		return false
	}
	if row.Wrote == "" || row.ConflictSeen != "" {
		return true
	}
	wrote, err := time.Parse(time.RFC3339Nano, row.Wrote)
	return err != nil || after(stamp, wrote.Add(echoGrace).Format(time.RFC3339Nano))
}

// get fetches the server's version, reading all fields in one call when the
// run is a pull and so likely to need many items.
func (r *run) get(ctx context.Context, id string) (*serverItem, error) {
	_, wasTouched := r.touched[r.remote.stamps[id].ID]
	if r.mode.Pull && !r.explicit && !wasTouched {
		if err := r.loadBulk(ctx); err != nil {
			return nil, err
		}
	}
	sv, err := r.fetch(ctx, id, wasTouched)
	if err != nil || len(r.pretend[sv.uuid]) == 0 {
		return sv, err
	}
	for _, e := range r.pretend[sv.uuid] {
		sv.it.SetRelation(e.typ, e.other, e.present)
	}
	sv.data = item.Render(sv.it)
	return sv, nil
}

// one applies the behaviour table to one item.
func (r *run) one(ctx context.Context, id string) error {
	row, f := r.rows[id], r.local.byID[id]
	if f != nil && f.err != nil {
		return fmt.Errorf("%s: %w", f.path, f.err)
	}
	if r.refused[id] {
		return nil // already reported
	}
	st, onServer := r.remote.stamps[id]
	if row == nil {
		return r.untracked(ctx, id, f, onServer)
	}

	data, err := r.reread(f)
	if err != nil {
		return err
	}
	deleted := data == nil
	changed := deleted || hashOf(data) != row.LocalHash

	if !onServer {
		return r.remotelyDeleted(ctx, row, f, deleted, changed)
	}
	remote, err := r.remotelyChanged(ctx, row, st.Stamp())
	if err != nil {
		return err
	}
	// A relation this run wrote from the other side changes this item too,
	// before the stamps show it.
	_, wasTouched := r.touched[row.UUID]
	remote = remote || (wasTouched && changed && r.mode.Push)

	if deleted {
		if !r.mode.Pull {
			r.warn("%s: its file was deleted; nothing is deleted on Plane (pull restores the file)", id)
			return nil
		}
		return r.restore(ctx, row, remote)
	}
	if r.Force && !r.mode.Push && (changed || r.explicit) {
		sv, err := r.get(ctx, id)
		if err != nil {
			return err
		}
		return r.apply(ctx, row, f, data, sv)
	}

	switch {
	case !changed && remote && r.mode.Pull:
		sv, err := r.get(ctx, id)
		if err != nil {
			return err
		}
		// It may have been edited while we were reading.
		now, err := r.reread(f)
		if err != nil {
			return err
		}
		if now == nil || hashOf(now) != row.LocalHash {
			return fmt.Errorf("its file changed during the run; run the command again")
		}
		return r.apply(ctx, row, f, now, sv)
	case changed && !remote && r.mode.Push:
		return r.push(ctx, row, f, data, nil)
	case changed && remote:
		sv, err := r.get(ctx, id)
		if err != nil {
			return err
		}
		if data, err = r.reread(f); err != nil {
			return err
		}
		if data == nil {
			return fmt.Errorf("its file was removed during the run")
		}
		// Identical sides: not a conflict, only bookkeeping to bring up to date.
		if string(data) == string(sv.data) {
			row.Seen = sv.stamp
			if when, ok := r.touched[row.UUID]; ok {
				row.Wrote = formatTime(when)
			}
			r.did("record %s as synced (local and server are identical)", id)
			return r.record(ctx, row, data)
		}
		if r.Force && r.mode.Push {
			return r.push(ctx, row, f, data, sv)
		}
		return r.conflict(ctx, row, f, data, sv, wasTouched)
	}
	return nil
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// apply replaces the local file with the server's version.
func (r *run) apply(ctx context.Context, row *store.Row, f *file, old []byte, sv *serverItem) error {
	if string(old) != string(sv.data) {
		r.did("pull %s → %s", row.Identifier, f.path)
	}
	if err := r.writeItem(f, sv.data); err != nil {
		return err
	}
	row.Seen, row.UUID = sv.stamp, sv.uuid
	return r.record(ctx, row, sv.data)
}

// restore brings back a file that was deleted locally.
func (r *run) restore(ctx context.Context, row *store.Row, remote bool) error {
	data, seen := []byte(row.Base), row.Seen
	if remote {
		sv, err := r.get(ctx, row.Identifier)
		if err != nil {
			return err
		}
		data, seen = sv.data, sv.stamp
	}
	it, err := item.Parse(data)
	if err != nil {
		return err
	}
	f, err := r.newFile(row.Identifier, it)
	if err != nil {
		return err
	}
	r.did("restore %s → %s", row.Identifier, f.path)
	if err := r.writeItem(f, data); err != nil {
		return err
	}
	r.local.byID[row.Identifier] = f
	row.Seen = seen
	return r.record(ctx, row, data)
}

func (r *run) remotelyDeleted(ctx context.Context, row *store.Row, f *file, deleted, changed bool) error {
	id := row.Identifier
	if !r.mode.Pull {
		switch {
		case deleted:
			r.warn("%s: deleted locally and gone from the server (pull will forget it)", id)
		case changed:
			r.refuse("REFUSED "+id+": changed locally but deleted or archived on Plane",
				"  Nothing was sent. The file is left as it is.")
		}
		return nil
	}
	if changed && !deleted && !r.Force {
		r.refuse("REFUSED "+id+": changed locally but deleted or archived on Plane",
			fmt.Sprintf("  The file %s is left as it is.\n%s", f.path,
				diff.Unified("base", "local", row.Base, string(f.data))))
		return nil
	}
	r.say("%s is deleted or archived on Plane", id)
	if !deleted {
		if err := r.removeFile(f.path); err != nil {
			return err
		}
		delete(r.local.byID, id)
	}
	if err := r.dropRemote(id); err != nil {
		return err
	}
	return r.deleteRow(ctx, id)
}

// untracked handles an identifier with no row in meta.db.
func (r *run) untracked(ctx context.Context, id string, f *file, onServer bool) error {
	switch {
	case !onServer && f == nil:
		return nil
	case !onServer:
		if r.mode.Push {
			return r.newItem(ctx, f)
		}
		return nil
	case f == nil:
		if !r.mode.Pull {
			return fmt.Errorf("no local file")
		}
		sv, err := r.get(ctx, id)
		if err != nil {
			return err
		}
		nf, err := r.newFile(id, sv.it)
		if err != nil {
			return err
		}
		r.did("create %s from Plane → %s", id, nf.path)
		if err := r.writeItem(nf, sv.data); err != nil {
			return err
		}
		r.local.byID[id] = nf
		return r.record(ctx, &store.Row{Identifier: id, UUID: sv.uuid, Seen: sv.stamp}, sv.data)
	}
	// A file for an item that exists but was never recorded: an interrupted
	// first pull, usually. Creating it again would duplicate it.
	sv, err := r.get(ctx, id)
	if err != nil {
		return err
	}
	data, err := r.reread(f)
	if err != nil {
		return err
	}
	row := &store.Row{Identifier: id, UUID: sv.uuid, Seen: sv.stamp}
	if string(data) == string(sv.data) {
		r.did("record %s as synced (local and server are identical)", id)
		return r.record(ctx, row, data)
	}
	if r.Force && r.mode.Pull && !r.mode.Push {
		return r.apply(ctx, row, f, data, sv)
	}
	r.refuse("REFUSED "+id+": "+f.path+" is not recorded in meta.db, and the item already exists on Plane",
		"  To take the server's version: plane-sync pull "+id+" -f\n"+
			"  To keep your text: move the file out of this directory, pull, then merge by hand.\n"+
			diff.Unified("server", "local", string(sv.data), string(data)))
	return nil
}

func (r *run) conflict(ctx context.Context, row *store.Row, f *file, data []byte, sv *serverItem, wasTouched bool) error {
	remotePath, err := r.writeRemote(row.Identifier, f, sv.data)
	if err != nil {
		return err
	}
	row.ConflictSeen = sv.stamp
	if err := r.putRow(ctx, row); err != nil {
		return err
	}
	id := row.Identifier
	var b strings.Builder
	if wasTouched {
		b.WriteString("  A likely cause: this run changed a relation of " + id + " by pushing the other item.\n")
		b.WriteString("  It may also be someone else's edit, so check the server's changes below.\n")
	}
	orNone := func(d string) string {
		if d == "" {
			return "  (no difference in synced fields)\n"
		}
		return d
	}
	b.WriteString("Changed locally:\n" + orNone(diff.Unified("base", "local", row.Base, string(data))))
	b.WriteString("Changed on Plane:\n" + orNone(diff.Unified("base", "server", row.Base, string(sv.data))))
	fmt.Fprintf(&b, "The server's version is in %s. To resolve:\n", remotePath)
	fmt.Fprintf(&b, "  1. edit %s until it holds both sets of changes\n", f.path)
	fmt.Fprintf(&b, "  2. plane-sync resolve %s\n", id)
	b.WriteString("  3. plane-sync push " + id + "\n")
	r.refuse("CONFLICT "+id+": changed both locally and on Plane; nothing was transferred", b.String())
	return nil
}

// Resolve marks conflicts as merged by hand.
func (s *Session) Resolve(ctx context.Context, ids []string) error {
	for _, id := range ids {
		row, path := s.rows[id], s.local.remotes[id]
		if row == nil || path == "" || row.ConflictSeen == "" {
			s.refuse("REFUSED "+id+": there is no conflict to resolve (no .remote file)", "")
			continue
		}
		if f := s.local.byID[id]; f != nil && f.err != nil {
			s.refuse(fmt.Sprintf("REFUSED %s: %s does not parse: %v", id, f.path, f.err), "")
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if _, err := item.Parse(data); err != nil {
			s.refuse(fmt.Sprintf("REFUSED %s: %s does not parse: %v", id, path, err), "")
			continue
		}
		row.Seen = row.ConflictSeen
		s.did("resolve %s: the server's version becomes the base copy", id)
		if err := s.record(ctx, row, data); err != nil {
			return err
		}
	}
	return ctx.Err()
}
