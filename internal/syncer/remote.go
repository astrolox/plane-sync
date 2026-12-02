package syncer

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
)

// remote is what this run has read from the server, fetched only as needed.
type remote struct {
	stamps map[string]plane.WorkItem // identifier -> stamp, from the start of the run
	ids    map[string]string         // uuid -> identifier, including remembered ones

	names *names
	bulk  map[string]plane.WorkItem // uuid -> full item; nil until loaded

	otherLoaded bool
}

// names maps UUIDs to names for each kind of thing a file refers to by name.
type names struct {
	states, labels, modules, users map[string]string
	moduleOf                       map[string][]string // item uuid -> module names; nil until loaded
	moduleIDs                      []string
	allUsersLoaded                 bool
}

func (s *Session) loadStamps(ctx context.Context) error {
	list, err := s.API.Stamps(ctx, s.Cfg.ProjectID)
	if err != nil {
		return fmt.Errorf("listing work items: %w", err)
	}
	r := &remote{stamps: map[string]plane.WorkItem{}}
	if r.ids, err = s.DB.Names(ctx, "item"); err != nil {
		return err
	}
	current := map[string]string{}
	for _, w := range list {
		if w.ArchivedAt != nil {
			continue
		}
		id := s.Cfg.Project + "-" + strconv.Itoa(w.SequenceID)
		r.stamps[id] = w
		r.ids[w.ID], current[w.ID] = id, id
	}
	for id, row := range s.rows {
		if _, ok := r.ids[row.UUID]; !ok {
			r.ids[row.UUID] = id
		}
	}
	s.remote = r
	if !s.Dry {
		// Old entries are kept: relations may point at archived items.
		return s.DB.SaveNames(ctx, "item", current, false)
	}
	return nil
}

func namedMap(list []plane.Named) map[string]string {
	out := map[string]string{}
	for _, n := range list {
		out[n.ID] = n.Name
	}
	return out
}

func (s *Session) loadNames(ctx context.Context) (*names, error) {
	if s.remote.names != nil {
		return s.remote.names, nil
	}
	p := s.Cfg.ProjectID
	states, err := s.API.States(ctx, p)
	if err != nil {
		return nil, err
	}
	labels, err := s.API.Labels(ctx, p)
	if err != nil {
		return nil, err
	}
	modules, err := s.API.Modules(ctx, p)
	if err != nil {
		return nil, err
	}
	members, err := s.API.Members(ctx, p)
	if err != nil {
		return nil, err
	}
	n := &names{states: namedMap(states), labels: namedMap(labels), modules: namedMap(modules), users: map[string]string{}}
	for _, m := range modules {
		n.moduleIDs = append(n.moduleIDs, m.ID)
	}
	for _, m := range members {
		n.users[m.ID] = m.DisplayName
	}
	if !s.Dry {
		for kind, m := range map[string]map[string]string{"state": n.states, "label": n.labels, "module": n.modules, "user": n.users} {
			if err := s.DB.SaveNames(ctx, kind, m, true); err != nil {
				return nil, err
			}
		}
	}
	s.remote.names = n
	return n, nil
}

func (s *Session) moduleMembership(ctx context.Context) (map[string][]string, error) {
	n, err := s.loadNames(ctx)
	if err != nil {
		return nil, err
	}
	if n.moduleOf != nil {
		return n.moduleOf, nil
	}
	of := map[string][]string{}
	for i, m := range n.moduleIDs {
		slog.Info("reading module membership", "module", i+1, "of", len(n.moduleIDs))
		items, err := s.API.ModuleItems(ctx, s.Cfg.ProjectID, m)
		if err != nil {
			return nil, err
		}
		for _, w := range items {
			of[w.ID] = append(of[w.ID], n.modules[m])
		}
	}
	n.moduleOf = of
	return of, nil
}

// loadBulk reads every item's fields in one call, for runs that need many.
func (s *Session) loadBulk(ctx context.Context) error {
	if s.remote.bulk != nil {
		return nil
	}
	list, err := s.API.WorkItems(ctx, s.Cfg.ProjectID)
	if err != nil {
		return err
	}
	s.remote.bulk = map[string]plane.WorkItem{}
	for _, w := range list {
		s.remote.bulk[w.ID] = w
	}
	return nil
}

func (s *Session) userName(ctx context.Context, uuid string) (string, error) {
	n, err := s.loadNames(ctx)
	if err != nil {
		return "", err
	}
	if name, ok := n.users[uuid]; ok {
		return name, nil
	}
	// Not a known member (removed from the project, perhaps).
	n.users[uuid] = uuid
	return uuid, nil
}

// identifierOf names an item by UUID, looking in other projects if needed.
// It returns "" for an item that cannot be named (deleted or archived).
func (s *Session) identifierOf(ctx context.Context, uuid string) (string, error) {
	if id, ok := s.remote.ids[uuid]; ok {
		return id, nil
	}
	if s.remote.otherLoaded {
		return "", nil
	}
	projects, err := s.API.Projects(ctx)
	if err != nil {
		return "", err
	}
	found := map[string]string{}
	for _, p := range projects {
		if p.ID == s.Cfg.ProjectID {
			continue
		}
		list, err := s.API.Stamps(ctx, p.ID)
		if err != nil {
			s.warn("cannot list project %s: %v", p.Identifier, err)
			continue
		}
		for _, w := range list {
			found[w.ID] = p.Identifier + "-" + strconv.Itoa(w.SequenceID)
		}
	}
	for k, v := range found {
		s.remote.ids[k] = v
	}
	s.remote.otherLoaded = true
	if !s.Dry {
		if err := s.DB.SaveNames(ctx, "item", found, false); err != nil {
			return "", err
		}
	}
	return s.remote.ids[uuid], nil
}

// uuidOf resolves an identifier, which may belong to another project.
func (s *Session) uuidOf(ctx context.Context, identifier string) (string, error) {
	if w, ok := s.remote.stamps[identifier]; ok {
		return w.ID, nil
	}
	project, _ := item.SplitIdentifier(identifier)
	if project == s.Cfg.Project {
		return "", fmt.Errorf("unknown item %q (not on the server, or archived)", identifier)
	}
	w, err := s.API.WorkItemByIdentifier(ctx, identifier)
	if plane.IsNotFound(err) {
		return "", fmt.Errorf("unknown item %q", identifier)
	}
	if err != nil {
		return "", err
	}
	s.remote.ids[w.ID] = identifier
	return w.ID, nil
}

// serverItem is the server's current version of one item.
type serverItem struct {
	it       *item.Item
	data     []byte // rendered in the file format
	comments []plane.Comment
	shortIDs map[string]string // comment uuid -> short id
	uuid     string
	stamp    string // change stamp this version is at least as new as
}

// fetch reads an item. With fresh, nothing cached from before this run's
// writes is used for its fields.
func (s *Session) fetch(ctx context.Context, identifier string, fresh bool) (*serverItem, error) {
	st, ok := s.remote.stamps[identifier]
	if !ok {
		return nil, fmt.Errorf("%s is not on the server", identifier)
	}
	n, err := s.loadNames(ctx)
	if err != nil {
		return nil, err
	}
	membership, err := s.moduleMembership(ctx)
	if err != nil {
		return nil, err
	}
	stamp := st.Stamp()
	w, cached := s.remote.bulk[st.ID]
	if fresh || !cached {
		got, err := s.API.WorkItem(ctx, s.Cfg.ProjectID, st.ID)
		if err != nil {
			return nil, err
		}
		w = *got
		if fresh {
			stamp = w.Stamp()
		}
	}
	comments, err := s.API.Comments(ctx, s.Cfg.ProjectID, st.ID)
	if err != nil {
		return nil, err
	}
	relations, err := s.API.Relations(ctx, s.Cfg.ProjectID, st.ID)
	if err != nil {
		return nil, err
	}

	it := &item.Item{
		ID: identifier, Title: w.Name, Priority: w.Priority,
		StartDate: w.StartDate, TargetDate: w.TargetDate,
		Relations: map[string][]string{},
	}
	if it.Priority == "" {
		it.Priority = "none"
	}
	name := func(kind string, m map[string]string, uuid string) (string, error) {
		if v, ok := m[uuid]; ok {
			return v, nil
		}
		return "", fmt.Errorf("%s uses a %s the server does not list (%s)", identifier, kind, uuid)
	}
	if w.State != "" {
		if it.State, err = name("state", n.states, string(w.State)); err != nil {
			return nil, err
		}
	}
	for _, l := range w.Labels {
		v, err := name("label", n.labels, string(l))
		if err != nil {
			return nil, err
		}
		it.Labels = append(it.Labels, v)
	}
	for _, a := range w.Assignees {
		v, err := s.userName(ctx, string(a))
		if err != nil {
			return nil, err
		}
		it.Assignees = append(it.Assignees, v)
	}
	it.Modules = slices.Clone(membership[st.ID])
	slices.Sort(it.Labels)
	slices.Sort(it.Modules)
	slices.Sort(it.Assignees)

	related := func(uuid string) (string, error) {
		v, err := s.identifierOf(ctx, uuid)
		if err == nil && v == "" {
			s.warn("%s refers to an item that cannot be named (deleted or archived?): %s; left out", identifier, uuid)
		}
		return v, err
	}
	if w.Parent != "" {
		if it.Parent, err = related(string(w.Parent)); err != nil {
			return nil, err
		}
	}
	for _, typ := range item.RelationTypes {
		for _, ref := range relations[typ] {
			v, err := related(string(ref))
			if err != nil {
				return nil, err
			}
			if v != "" {
				it.SetRelation(typ, v, true)
			}
		}
	}
	if it.Description, err = item.FromHTML(w.DescriptionHTML); err != nil {
		return nil, err
	}
	it.Description = item.EscapeHeadings(it.Description)

	slices.SortStableFunc(comments, func(a, b plane.Comment) int { return strings.Compare(a.CreatedAt, b.CreatedAt) })
	short := shortIDs(comments)
	for _, c := range comments {
		cm, err := s.comment(ctx, c, short[c.ID])
		if err != nil {
			return nil, err
		}
		it.Comments = append(it.Comments, cm)
	}
	return &serverItem{it: it, data: item.Render(it), comments: comments, shortIDs: short, uuid: st.ID, stamp: stamp}, nil
}

func (s *Session) comment(ctx context.Context, c plane.Comment, short string) (item.Comment, error) {
	author := string(c.Actor)
	if author == "" {
		author = string(c.CreatedBy)
	}
	author, err := s.userName(ctx, author)
	if err != nil {
		return item.Comment{}, err
	}
	when := c.CreatedAt
	if t, err := time.Parse(time.RFC3339Nano, c.CreatedAt); err == nil {
		when = t.UTC().Format("2006-01-02 15:04")
	}
	body, err := item.FromHTML(c.HTML)
	if err != nil {
		return item.Comment{}, err
	}
	return item.Comment{ID: short, Heading: when + " · " + author + " · " + short, Body: item.EscapeHeadings(body)}, nil
}

// shortID is "c-" and the first n hex digits of a comment's UUID.
func shortID(uuid string, n int) string {
	hex := strings.ReplaceAll(uuid, "-", "")
	return "c-" + hex[:min(n, len(hex))]
}

// shortIDs gives each comment a short id, longer than usual only where two
// comments on the item would otherwise share one.
func shortIDs(comments []plane.Comment) map[string]string {
	count := map[string]int{}
	for _, c := range comments {
		count[shortID(c.ID, 6)]++
	}
	out := map[string]string{}
	for _, c := range comments {
		id := shortID(c.ID, 6)
		if count[id] > 1 {
			id = shortID(c.ID, 12)
		}
		out[c.ID] = id
	}
	return out
}

// commentUUID finds the comment a short id in a file refers to.
func commentUUID(comments []plane.Comment, short string) (string, error) {
	prefix := strings.TrimPrefix(short, "c-")
	var found []string
	for _, c := range comments {
		if strings.HasPrefix(strings.ReplaceAll(c.ID, "-", ""), prefix) {
			found = append(found, c.ID)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", fmt.Errorf("comment %s is not on the server", short)
	}
	return "", fmt.Errorf("comment id %s matches more than one comment", short)
}
