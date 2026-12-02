package syncer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

// step is one write to the server.
type step struct {
	desc string
	call plane.Call
	out  any
	// done applies the successful write to what is now known to be synced.
	done func(synced *item.Item, when time.Time)
}

// plan is everything needed to make the server match a file.
type plan struct {
	steps   []*step
	rewrite bool // the file must be rewritten after the push
}

// lookup resolves names to UUIDs of one kind.
func lookup(kind string, m map[string]string, name string) (string, error) {
	var found []string
	for uuid, n := range m {
		if n == name {
			found = append(found, uuid)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		known := slices.Sorted(maps.Values(m))
		return "", fmt.Errorf("unknown %s %q (known: %s)", kind, name, strings.Join(known, ", "))
	}
	return "", fmt.Errorf("%s name %q is ambiguous on Plane", kind, name)
}

func lookupAll(kind string, m map[string]string, list []string) ([]string, error) {
	out := []string{}
	for _, name := range list {
		uuid, err := lookup(kind, m, name)
		if err != nil {
			return nil, err
		}
		out = append(out, uuid)
	}
	return out, nil
}

func asSet(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func sameSet(a, b []string) bool { return slices.Equal(asSet(a), asSet(b)) }

// fields builds the work item fields that differ between from and to, or
// with all, every field. from is nil for a new item.
func (r *run) fields(ctx context.Context, from, to *item.Item, all bool) (map[string]any, []string, error) {
	n, err := r.loadNames(ctx)
	if err != nil {
		return nil, nil, err
	}
	create := from == nil
	if create {
		from = &item.Item{}
	}
	body := map[string]any{}
	var desc []string
	changed := func(differs bool, value string) bool {
		if differs {
			desc = append(desc, value)
		}
		return differs || all
	}
	arrow := func(name, a, b string) string {
		if create {
			return fmt.Sprintf("%s %s", name, orDash(b))
		}
		return fmt.Sprintf("%s %s → %s", name, orDash(a), orDash(b))
	}
	list := func(name string, a, b []string) string {
		return arrow(name, "["+strings.Join(a, ", ")+"]", "["+strings.Join(b, ", ")+"]")
	}

	if strings.TrimSpace(to.Title) == "" {
		return nil, nil, errors.New("title is empty")
	}
	if changed(to.Title != from.Title, arrow("title", from.Title, to.Title)) {
		body["name"] = to.Title
	}
	if to.State == "" && !create {
		return nil, nil, errors.New("state is empty")
	}
	if to.State != "" && changed(to.State != from.State, arrow("state", from.State, to.State)) {
		if body["state"], err = lookup("state", n.states, to.State); err != nil {
			return nil, nil, err
		}
	}
	priority := to.Priority
	if priority == "" {
		priority = "none"
	}
	if !slices.Contains(item.Priorities, priority) {
		return nil, nil, fmt.Errorf("unknown priority %q (want %s)", priority, strings.Join(item.Priorities, ", "))
	}
	if changed(create || priority != from.Priority, arrow("priority", from.Priority, priority)) {
		body["priority"] = priority
	}
	if changed(!sameSet(to.Labels, from.Labels), list("labels", from.Labels, to.Labels)) {
		if body["labels"], err = lookupAll("label", n.labels, asSet(to.Labels)); err != nil {
			return nil, nil, err
		}
	}
	if changed(!sameSet(to.Assignees, from.Assignees), list("assignees", from.Assignees, to.Assignees)) {
		if body["assignees"], err = lookupAll("user", n.users, asSet(to.Assignees)); err != nil {
			return nil, nil, err
		}
	}
	nullable := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	if changed(to.Parent != from.Parent, arrow("parent", from.Parent, to.Parent)) {
		var uuid string
		if to.Parent != "" {
			if uuid, err = r.uuidOf(ctx, to.Parent); err != nil {
				return nil, nil, err
			}
		}
		body["parent"] = nullable(uuid)
	}
	if changed(to.StartDate != from.StartDate, arrow("start_date", from.StartDate, to.StartDate)) {
		body["start_date"] = nullable(to.StartDate)
	}
	if changed(to.TargetDate != from.TargetDate, arrow("target_date", from.TargetDate, to.TargetDate)) {
		body["target_date"] = nullable(to.TargetDate)
	}
	if changed(to.Description != from.Description, "description") {
		if body["description_html"], err = item.ToHTML(to.Description); err != nil {
			return nil, nil, err
		}
	}
	return body, desc, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// planChildren plans the module, relation and comment writes that turn from
// into to. server is set for a forced push over a conflict. It may edit
// to.Comments, putting back comments the file dropped.
func (r *run) planChildren(ctx context.Context, p *plan, id, uuid string, from, to *item.Item, server *serverItem) error {
	n, err := r.loadNames(ctx)
	if err != nil {
		return err
	}
	project := r.Cfg.ProjectID

	for _, m := range asSet(to.Modules) {
		if slices.Contains(from.Modules, m) {
			continue
		}
		mid, err := lookup("module", n.modules, m)
		if err != nil {
			return err
		}
		p.steps = append(p.steps, &step{desc: "add to module " + m, call: plane.AddModuleCall(project, mid, uuid),
			done: func(s *item.Item, _ time.Time) { s.Modules = append(s.Modules, m) }})
	}
	for _, m := range asSet(from.Modules) {
		if slices.Contains(to.Modules, m) {
			continue
		}
		mid, err := lookup("module", n.modules, m)
		if err != nil {
			return err
		}
		p.steps = append(p.steps, &step{desc: "remove from module " + m, call: plane.RemoveModuleCall(project, mid, uuid),
			done: func(s *item.Item, _ time.Time) {
				s.Modules = slices.DeleteFunc(s.Modules, func(x string) bool { return x == m })
			}})
	}

	if err := r.planRelations(ctx, p, id, uuid, from, to); err != nil {
		return err
	}
	return r.planComments(ctx, p, id, uuid, from, to, server)
}

func (r *run) planRelations(ctx context.Context, p *plan, id, uuid string, from, to *item.Item) error {
	others := map[string]bool{}
	for _, typ := range item.RelationTypes {
		for _, o := range slices.Concat(from.Relations[typ], to.Relations[typ]) {
			if from.HasRelation(typ, o) != to.HasRelation(typ, o) {
				others[o] = true
			}
		}
	}
	list := slices.Collect(maps.Keys(others))
	item.SortIdentifiers(list)
	for _, other := range list {
		if other == id {
			return fmt.Errorf("%s cannot be related to itself", id)
		}
		otherUUID, err := r.uuidOf(ctx, other)
		if err != nil {
			return err
		}
		removal := slices.ContainsFunc(item.RelationTypes, func(t string) bool {
			return from.HasRelation(t, other) && !to.HasRelation(t, other)
		})
		// touch notes that the write also changes the other item.
		touch := func(when time.Time, typ string, present bool) {
			r.touched[otherUUID] = when
			if r.Dry {
				r.pretend[otherUUID] = append(r.pretend[otherUUID], relationEdit{item.Inverse[typ], id, present})
			}
		}
		if removal {
			// The API removes everything between two items at once, so what
			// is still wanted is added again below.
			p.steps = append(p.steps, &step{desc: "remove relation with " + other,
				call: plane.RemoveRelationCall(r.Cfg.ProjectID, uuid, otherUUID),
				done: func(s *item.Item, when time.Time) {
					for _, t := range item.RelationTypes {
						s.SetRelation(t, other, false)
						touch(when, t, false)
					}
				}})
		}
		for _, typ := range item.RelationTypes {
			if !to.HasRelation(typ, other) || (!removal && from.HasRelation(typ, other)) {
				continue
			}
			p.steps = append(p.steps, &step{desc: "relation " + typ + " " + other,
				call: plane.AddRelationCall(r.Cfg.ProjectID, uuid, typ, otherUUID),
				done: func(s *item.Item, when time.Time) {
					s.SetRelation(typ, other, true)
					touch(when, typ, true)
				}})
		}
	}
	return nil
}

func (r *run) planComments(ctx context.Context, p *plan, id, uuid string, from, to *item.Item, server *serverItem) error {
	known := map[string]item.Comment{}
	for _, c := range from.Comments {
		known[c.ID] = c
	}
	inFile := map[string]bool{}
	var kept []item.Comment
	for _, c := range to.Comments {
		if c.ID == "" {
			if c.Body == "" {
				return errors.New("a new comment is empty")
			}
			kept = append(kept, c)
			continue
		}
		if inFile[c.ID] {
			return fmt.Errorf("comment %s appears twice", c.ID)
		}
		inFile[c.ID] = true
		if _, ok := known[c.ID]; !ok {
			if server == nil {
				return fmt.Errorf("comment %s is not one this item had at the last sync (use \"## %s\" to add a comment)", c.ID, item.NewHeading)
			}
			r.say("notice: %s: comment %s no longer exists on Plane; dropped from the file", id, c.ID)
			p.rewrite = true
			continue
		}
		if c.Heading != known[c.ID].Heading {
			c.Heading = known[c.ID].Heading // headings are not editable
			p.rewrite = true
		}
		kept = append(kept, c)
	}

	// Comments are never deleted: put back any the file no longer has.
	for i, c := range from.Comments {
		if inFile[c.ID] {
			continue
		}
		at := 0
		for _, prev := range from.Comments[:i] {
			if j := slices.IndexFunc(kept, func(k item.Comment) bool { return k.ID == prev.ID }); j >= 0 {
				at = max(at, j+1)
			}
		}
		kept = slices.Insert(kept, at, c)
		inFile[c.ID] = true
		p.rewrite = true
		r.say("notice: %s: comment %s is not in the file; comments are never deleted, so it is put back", id, c.ID)
	}
	to.Comments = kept

	var serverComments []plane.Comment
	if server != nil {
		serverComments = server.comments
	}
	for _, c := range kept {
		if c.ID == "" || c.Body == known[c.ID].Body {
			continue
		}
		if serverComments == nil {
			var err error
			if serverComments, err = r.API.Comments(ctx, r.Cfg.ProjectID, uuid); err != nil {
				return err
			}
		}
		commentID, err := commentUUID(serverComments, c.ID)
		if err != nil {
			return err
		}
		html, err := item.ToHTML(c.Body)
		if err != nil {
			return err
		}
		short, body := c.ID, c.Body
		p.steps = append(p.steps, &step{desc: "update comment " + short,
			call: plane.UpdateCommentCall(r.Cfg.ProjectID, uuid, commentID, html),
			done: func(s *item.Item, _ time.Time) {
				for i := range s.Comments {
					if s.Comments[i].ID == short {
						s.Comments[i].Body = body
					}
				}
			}})
	}
	// Existing ids, so that a new comment's short id does not collide.
	taken := maps.Clone(inFile)
	for i := range kept {
		if kept[i].ID != "" {
			continue
		}
		body := kept[i].Body
		html, err := item.ToHTML(body)
		if err != nil {
			return err
		}
		created := &plane.Comment{}
		st := &step{desc: "new comment", call: plane.AddCommentCall(r.Cfg.ProjectID, uuid, html), out: created}
		st.done = func(s *item.Item, when time.Time) {
			if r.Dry {
				return
			}
			short := shortID(created.ID, 6)
			if taken[short] {
				short = shortID(created.ID, 12)
			}
			taken[short] = true
			if created.CreatedAt == "" {
				created.CreatedAt = formatTime(when)
			}
			cm, err := r.comment(context.WithoutCancel(ctx), *created, short)
			if err != nil {
				r.warn("%s: %v", id, err)
				return
			}
			cm.Body = body // keep the text as written
			to.Comments[i] = cm
			s.Comments = append(s.Comments, cm)
		}
		p.steps = append(p.steps, st)
		p.rewrite = true
	}
	return nil
}

// execute makes the planned writes in order, stopping at the first failure.
// It returns the time of the last successful write.
func (r *run) execute(ctx context.Context, id string, p *plan, synced *item.Item) (last time.Time, done int, err error) {
	for _, st := range p.steps {
		if ctx.Err() != nil {
			return last, done, ctx.Err()
		}
		if r.Dry {
			r.say("would: %s %s  (%s: %s)%s", st.call.Method, st.call.Path, id, st.desc, bodyText(st.call.Body))
			st.done(synced, time.Now())
			done++
			continue
		}
		when, err := r.API.Send(ctx, st.call, st.out)
		if err != nil {
			return last, done, fmt.Errorf("%s failed: %w", st.desc, err)
		}
		r.say("push %s: %s", id, st.desc)
		st.done(synced, when)
		last, done = when, done+1
	}
	return last, done, nil
}

func bodyText(body map[string]any) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(body)) {
		v := fmt.Sprintf("%v", body[k])
		if body[k] == nil {
			v = "null"
		}
		if len(v) > 100 {
			v = strings.ToValidUTF8(v[:100], "") + "..."
		}
		fmt.Fprintf(&b, "\n    %s: %s", k, strings.ReplaceAll(v, "\n", `\n`))
	}
	return b.String()
}

// push sends a changed file to the server. server is set when forcing over a
// conflict: the whole item is then sent, compared with the server's version.
func (r *run) push(ctx context.Context, row *store.Row, f *file, data []byte, server *serverItem) error {
	id := row.Identifier
	to, err := item.Parse(data)
	if err != nil {
		return err
	}
	if to.Priority == "" {
		to.Priority = "none"
	}
	var from *item.Item
	if server != nil {
		from = server.it
	} else if from, err = item.Parse([]byte(row.Base)); err != nil {
		return fmt.Errorf("base copy in meta.db: %w", err)
	}

	// Plan everything first: an unknown name must mean nothing is sent.
	p := &plan{}
	body, desc, err := r.fields(ctx, from, to, server != nil)
	if err != nil {
		return fmt.Errorf("nothing sent: %w", err)
	}
	if server != nil {
		desc = append([]string{"whole item, overwriting Plane"}, desc...)
	}
	if len(body) > 0 {
		p.steps = append(p.steps, &step{desc: strings.Join(desc, ", "),
			call: plane.UpdateItemCall(r.Cfg.ProjectID, row.UUID, body),
			done: func(s *item.Item, _ time.Time) { copyFields(s, to) }})
	}
	posted := to.Clone()
	if err := r.planChildren(ctx, p, id, row.UUID, from, to, server); err != nil {
		return fmt.Errorf("nothing sent: %w", err)
	}
	if !slices.Equal(posted.Comments, to.Comments) {
		p.rewrite = true
	}
	if server != nil {
		row.Seen = server.stamp
	}
	return r.send(ctx, row, f, data, p, from.Clone(), to)
}

// send executes a plan and brings the file and its row up to date.
func (r *run) send(ctx context.Context, row *store.Row, f *file, data []byte, p *plan, synced, to *item.Item) error {
	last, done, sendErr := r.execute(ctx, row.Identifier, p, synced)
	if sendErr != nil && done == 0 {
		return sendErr
	}
	if !last.IsZero() {
		row.Wrote = formatTime(last)
	}
	final := data
	if p.rewrite {
		final = item.Render(to)
	}

	// Do not overwrite edits made while we were sending.
	now, err := r.reread(f)
	if err != nil {
		return err
	}
	if hashOf(now) == hashOf(data) {
		if err := r.writeItem(f, final); err != nil {
			return err
		}
	} else {
		r.warn("%s changed while it was being pushed; it was not rewritten. Check it for \"## new\" comments already posted",
			f.path)
	}

	if sendErr != nil {
		// Record exactly what reached the server, so that the rest is still
		// a local change and our own writes are not seen as remote ones.
		partial := item.Render(synced)
		if err := r.record(ctx, row, partial); err != nil {
			return err
		}
		return fmt.Errorf("partly pushed (%d of %d writes): %w", done, len(p.steps), sendErr)
	}
	if done == 0 {
		r.did("record %s as synced (nothing to send)", row.Identifier)
	}
	return r.record(ctx, row, final)
}

func copyFields(dst, src *item.Item) {
	dst.Title, dst.State, dst.Priority = src.Title, src.State, src.Priority
	dst.Labels, dst.Assignees = slices.Clone(src.Labels), slices.Clone(src.Assignees)
	dst.Parent, dst.StartDate, dst.TargetDate = src.Parent, src.StartDate, src.TargetDate
	dst.Description = src.Description
}

// newItem creates a local item on the server, then pushes its modules,
// relations and comments like any other change.
func (r *run) newItem(ctx context.Context, f *file) error {
	data, err := r.reread(f)
	if err != nil {
		return err
	}
	if data == nil {
		return nil
	}
	if f.err != nil {
		return f.err
	}
	to := f.it.Clone()
	oldID := to.ID
	if to.Priority == "" {
		to.Priority = "none"
	}
	if project, _ := item.SplitIdentifier(oldID); oldID != "" && project != r.Cfg.Project {
		return fmt.Errorf("id %s belongs to another project; remove the id: line to create a new item in %s", oldID, r.Cfg.Project)
	}
	for _, c := range to.Comments {
		if c.ID != "" {
			return fmt.Errorf("a new item cannot have existing comment %s", c.ID)
		}
		if c.Body == "" {
			return errors.New("a new comment is empty")
		}
	}

	// Check every name before creating anything.
	body, desc, err := r.fields(ctx, nil, to, false)
	if err != nil {
		return fmt.Errorf("nothing sent: %w", err)
	}
	check := &plan{}
	empty := &item.Item{}
	if err := r.planChildren(ctx, check, "(new)", "(new)", empty, to.Clone(), nil); err != nil {
		return fmt.Errorf("nothing sent: %w", err)
	}

	call := plane.CreateItemCall(r.Cfg.ProjectID, body)
	label := f.path
	if r.Dry {
		r.say("would: %s %s  (create item from %s: %s)%s", call.Method, call.Path, label, strings.Join(desc, ", "), bodyText(call.Body))
		for _, st := range check.steps {
			r.say("would: %s %s  (new item: %s)%s", st.call.Method, st.call.Path, st.desc, bodyText(st.call.Body))
		}
		r.say("would: write %s with its new id and rename it", label)
		return nil
	}
	var created plane.WorkItem
	when, err := r.API.Send(ctx, call, &created)
	if err != nil {
		return err
	}
	if created.ID == "" || created.SequenceID == 0 {
		return errors.New("the create response has no id; check Plane before pushing again, or the item may be duplicated")
	}
	id := fmt.Sprintf("%s-%d", r.Cfg.Project, created.SequenceID)
	r.say("push %s: created from %s", id, label)
	r.remote.ids[created.ID] = id
	r.remote.stamps[id] = created
	if err := r.DB.SaveNames(context.WithoutCancel(ctx), "item", map[string]string{created.ID: id}, false); err != nil {
		r.warn("%v", err)
	}

	to.ID = id
	if to.State == "" {
		to.State = r.remote.names.states[string(created.State)]
	}
	// Write the id down before anything else can fail, so that a retry never
	// creates the item twice.
	r.local.noID = slices.DeleteFunc(r.local.noID, func(x *file) bool { return x == f })
	if oldID != "" {
		delete(r.local.byID, oldID)
	}
	withID := item.Render(to)
	if err := r.writeItem(f, withID); err != nil {
		return fmt.Errorf("created %s but could not write %s; add \"id: %s\" to it by hand: %w", id, label, id, err)
	}
	r.local.byID[id] = f

	synced := to.Clone()
	synced.Modules, synced.Comments, synced.Relations = nil, nil, map[string][]string{}
	seen := created.Stamp()
	if seen == "" {
		seen = formatTime(when)
	}
	row := &store.Row{Identifier: id, UUID: created.ID, Seen: seen, Wrote: formatTime(when)}
	if err := r.record(ctx, row, item.Render(synced)); err != nil {
		return err
	}

	p := &plan{}
	if err := r.planChildren(ctx, p, id, created.ID, synced.Clone(), to, nil); err != nil {
		return err
	}
	if len(p.steps) > 0 {
		if err := r.send(ctx, row, f, withID, p, synced, to); err != nil {
			return err
		}
	} else if err := r.record(ctx, row, withID); err != nil {
		return err
	}
	return r.mirrorNewRelations(to)
}

// mirrorNewRelations adds a new item's relations to the other items' files,
// which could not name it before it existed.
func (r *run) mirrorNewRelations(it *item.Item) error {
	edits := map[string][]relationEdit{}
	for _, typ := range item.RelationTypes {
		for _, other := range it.Relations[typ] {
			edits[other] = append(edits[other], relationEdit{item.Inverse[typ], it.ID, true})
		}
	}
	ids := slices.Collect(maps.Keys(edits))
	item.SortIdentifiers(ids)
	for _, id := range ids {
		if f := r.local.byID[id]; f != nil && f.err == nil && r.rows[id] != nil {
			if err := r.editRelations(f, edits[id]); err != nil {
				return err
			}
		}
	}
	return nil
}
