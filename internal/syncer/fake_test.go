package syncer

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fatih/color"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

func TestMain(m *testing.M) {
	color.NoColor = true
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// A fake Plane server. It keeps work items, comments, relations and module
// membership in memory and behaves as SPEC.md's "API facts" describe: every
// change moves last_activity_at; a relation moves both items.

const (
	wsName         = "ws"
	projectID      = "11111111-1111-4111-8111-111111111111"
	projectKey     = "EX"
	otherProjectID = "22222222-2222-4222-8222-222222222222"
	otherKey       = "OTH"
)

type fComment struct {
	ID      string
	HTML    string
	Actor   string
	Created time.Time
	Updated time.Time
}

type fItem struct {
	Key       string // the project's identifier, when it is not the one being synced
	ID        string
	Seq       int
	Name      string
	State     string // uuid
	Priority  string
	Labels    []string // uuids
	Assignees []string // uuids
	Modules   []string // uuids
	Parent    string   // uuid
	Start     string
	Target    string
	Desc      string
	Created   time.Time
	Updated   time.Time
	Activity  time.Time
	Archived  bool
	Comments  []*fComment
	Rel       map[string][]string // relation type -> uuids
}

type call struct {
	Method string
	Path   string // relative to the workspace
	Body   map[string]any
}

type fakePlane struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	now      time.Time
	items    map[string]*fItem
	states   []plane.Named
	labels   []plane.Named
	modules  []plane.Named
	members  []plane.Member
	nextSeq  int
	nextUUID int
	requests int
	calls    []call
	fail     func(method, path string) int // a status to return for a write, or 0
	status   int                           // a status for every request, or 0
	onWrite  func(method, path string)     // called as each write arrives, before it is applied
	other    bool                          // a second project, OTH, exists
	otherSeq int
}

func uuidFor(kind string, n int) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s-%d", kind, n)))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

func newFakePlane(t *testing.T) *fakePlane {
	t.Helper()
	fp := &fakePlane{
		t:     t,
		now:   time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC),
		items: map[string]*fItem{},
	}
	for i, n := range []string{"Backlog", "Todo", "In Progress", "Done"} {
		fp.states = append(fp.states, plane.Named{ID: uuidFor("state", i), Name: n})
	}
	for i, n := range []string{"bug", "cli", "docs"} {
		fp.labels = append(fp.labels, plane.Named{ID: uuidFor("label", i), Name: n})
	}
	for i, n := range []string{"Alpha", "Beta"} {
		fp.modules = append(fp.modules, plane.Named{ID: uuidFor("module", i), Name: n})
	}
	for i, n := range []string{"jane", "joe"} {
		fp.members = append(fp.members, plane.Member{ID: uuidFor("member", i), DisplayName: n})
	}
	fp.srv = httptest.NewServer(fp)
	t.Cleanup(fp.srv.Close)
	return fp
}

func (fp *fakePlane) apiBase() string { return fp.srv.URL + "/api/v1" }

func (fp *fakePlane) uuid(kind string) string {
	fp.nextUUID++
	return uuidFor(kind+"-new", fp.nextUUID)
}

func (fp *fakePlane) stateID(name string) string  { return fp.lookup(fp.states, name) }
func (fp *fakePlane) labelID(name string) string  { return fp.lookup(fp.labels, name) }
func (fp *fakePlane) moduleID(name string) string { return fp.lookup(fp.modules, name) }
func (fp *fakePlane) memberID(name string) string {
	for _, m := range fp.members {
		if m.DisplayName == name {
			return m.ID
		}
	}
	fp.t.Fatalf("fake: no member %q", name)
	return ""
}

func (fp *fakePlane) lookup(list []plane.Named, name string) string {
	for _, n := range list {
		if n.Name == name {
			return n.ID
		}
	}
	fp.t.Fatalf("fake: no such name %q", name)
	return ""
}

// seed adds a work item and returns its identifier. fill sets its fields.
func (fp *fakePlane) seed(name, state string, fill func(it *fItem)) string {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.nextSeq++
	fp.now = fp.now.Add(time.Minute)
	it := &fItem{
		ID: uuidFor("item", fp.nextSeq), Seq: fp.nextSeq, Name: name, State: fp.stateIDLocked(state),
		Priority: "none", Created: fp.now, Updated: fp.now, Activity: fp.now,
		Rel: map[string][]string{},
	}
	if fill != nil {
		fill(it)
	}
	fp.items[it.ID] = it
	return projectKey + "-" + strconv.Itoa(it.Seq)
}

func (fp *fakePlane) stateIDLocked(name string) string { return fp.lookup(fp.states, name) }

func (fp *fakePlane) byIdent(ident string) *fItem {
	key, n := item.SplitIdentifier(ident)
	for _, it := range fp.items {
		if it.Seq == n && (it.Key == key || (it.Key == "" && key == projectKey)) {
			return it
		}
	}
	fp.t.Fatalf("fake: no item %s", ident)
	return nil
}

// addOtherProject adds a second project, OTH, with one item for each name, and
// returns the items' identifiers.
func (fp *fakePlane) addOtherProject(names ...string) []string {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.other = true
	var ids []string
	for _, name := range names {
		fp.otherSeq++
		it := &fItem{
			Key: otherKey, ID: uuidFor("other-item", fp.otherSeq), Seq: fp.otherSeq, Name: name,
			State: fp.states[0].ID, Priority: "none", Created: fp.now, Updated: fp.now, Activity: fp.now,
			Rel: map[string][]string{},
		}
		fp.items[it.ID] = it
		ids = append(ids, otherKey+"-"+strconv.Itoa(it.Seq))
	}
	return ids
}

// get returns a copy of an item.
func (fp *fakePlane) get(ident string) fItem {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return *fp.byIdent(ident)
}

// edit changes an item as another person would, a minute after the last event.
func (fp *fakePlane) edit(ident string, fn func(it *fItem)) {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	it := fp.byIdent(ident)
	fp.now = fp.now.Add(time.Minute)
	fn(it)
	it.Updated, it.Activity = fp.now, fp.now
}

func (fp *fakePlane) archive(ident string) { fp.edit(ident, func(it *fItem) { it.Archived = true }) }

func (fp *fakePlane) requestCount() int {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return fp.requests
}

// writes returns the writes received since the last reset.
func (fp *fakePlane) writes() []call {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return slices.Clone(fp.calls)
}

func (fp *fakePlane) reset() {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.calls = nil
	fp.requests = 0
}

func (fp *fakePlane) failWrites(fn func(method, path string) int) {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.fail = fn
}

func (fp *fakePlane) failAll(status int) {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.status = status
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (fp *fakePlane) itemJSON(it *fItem) map[string]any {
	var archived any
	if it.Archived {
		archived = ts(it.Activity)
	}
	return map[string]any{
		"id": it.ID, "sequence_id": it.Seq, "name": it.Name, "state": it.State, "priority": it.Priority,
		"labels": nonNil(it.Labels), "assignees": nonNil(it.Assignees), "parent": orNil(it.Parent),
		"start_date": orNil(it.Start), "target_date": orNil(it.Target), "description_html": it.Desc,
		"created_at": ts(it.Created), "updated_at": ts(it.Updated), "last_activity_at": ts(it.Activity),
		"archived_at": archived,
	}
}

func (fp *fakePlane) reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func page(results []any) map[string]any {
	if results == nil {
		results = []any{}
	}
	return map[string]any{"results": results, "next_cursor": "", "next_page_results": false}
}

func strList(v any) []string {
	out := []string{}
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	return out
}

func (fp *fakePlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	fp.requests++

	var body map[string]any
	if data, _ := io.ReadAll(r.Body); len(data) > 0 {
		_ = json.Unmarshal(data, &body)
	}
	write := r.Method != http.MethodGet
	if write {
		fp.now = fp.now.Add(time.Second)
	}
	w.Header().Set("Date", fp.now.UTC().Format(http.TimeFormat))
	if fp.status != 0 {
		fp.reply(w, fp.status, map[string]string{"error": "forced"})
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/v1/workspaces/"+wsName+"/")
	if !ok {
		fp.reply(w, 404, nil)
		return
	}
	if write {
		fp.calls = append(fp.calls, call{r.Method, path, body})
		if fp.onWrite != nil {
			fp.onWrite(r.Method, path)
		}
		if fp.fail != nil {
			if st := fp.fail(r.Method, path); st != 0 {
				fp.reply(w, st, map[string]string{"error": "injected"})
				return
			}
		}
	}
	p := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(p) == 1 && p[0] == "projects":
		projects := []any{map[string]any{"id": projectID, "identifier": projectKey, "name": "Example"}}
		if fp.other {
			projects = append(projects, map[string]any{"id": otherProjectID, "identifier": otherKey, "name": "Other"})
		}
		fp.reply(w, 200, page(projects))
	case fp.other && len(p) == 3 && p[0] == "projects" && p[1] == otherProjectID && p[2] == "work-items" && r.Method == "GET":
		var out []any
		for _, it := range fp.sortedItems() {
			if it.Key == otherKey {
				out = append(out, fp.itemJSON(it))
			}
		}
		fp.reply(w, 200, page(out))
	case len(p) == 2 && p[0] == "work-items" && r.Method == "GET": // by identifier, from any project
		for _, it := range fp.items {
			key := it.Key
			if key == "" {
				key = projectKey
			}
			if strings.EqualFold(p[1], key+"-"+strconv.Itoa(it.Seq)) {
				fp.reply(w, 200, fp.itemJSON(it))
				return
			}
		}
		fp.reply(w, 404, map[string]string{"error": "no such item"})
	case len(p) >= 3 && p[0] == "projects" && p[1] == projectID:
		fp.project(w, r, p[2:], body)
	default:
		fp.reply(w, 404, map[string]string{"error": "no route " + path})
	}
}

func (fp *fakePlane) project(w http.ResponseWriter, r *http.Request, p []string, body map[string]any) {
	m := r.Method
	switch {
	case m == "GET" && len(p) == 1 && p[0] == "states":
		fp.reply(w, 200, page(namedJSON(fp.states)))
	case m == "GET" && len(p) == 1 && p[0] == "labels":
		fp.reply(w, 200, page(namedJSON(fp.labels)))
	case m == "GET" && len(p) == 1 && p[0] == "modules":
		fp.reply(w, 200, page(namedJSON(fp.modules)))
	case m == "GET" && len(p) == 1 && p[0] == "members":
		var out []any
		for _, mem := range fp.members {
			out = append(out, map[string]any{"id": mem.ID, "display_name": mem.DisplayName})
		}
		fp.reply(w, 200, out) // a bare array, as the real endpoint may send
	case p[0] == "modules" && len(p) >= 3 && p[2] == "module-issues":
		fp.moduleIssues(w, m, p, body)
	case p[0] == "work-items" && len(p) == 1:
		fp.workItems(w, m, body)
	case p[0] == "work-items" && len(p) >= 2:
		it := fp.items[p[1]]
		if it == nil {
			fp.reply(w, 404, map[string]string{"error": "no such item"})
			return
		}
		fp.workItem(w, m, it, p[2:], body)
	default:
		fp.reply(w, 404, map[string]string{"error": "no route"})
	}
}

func namedJSON(list []plane.Named) []any {
	var out []any
	for _, n := range list {
		out = append(out, map[string]any{"id": n.ID, "name": n.Name})
	}
	return out
}

func (fp *fakePlane) sortedItems() []*fItem {
	var all []*fItem
	for _, it := range fp.items {
		all = append(all, it)
	}
	slices.SortFunc(all, func(a, b *fItem) int { return a.Seq - b.Seq })
	return all
}

func (fp *fakePlane) workItems(w http.ResponseWriter, method string, body map[string]any) {
	switch method {
	case "GET":
		var out []any
		for _, it := range fp.sortedItems() {
			if it.Key == "" {
				out = append(out, fp.itemJSON(it)) // archived items are listed with archived_at set
			}
		}
		fp.reply(w, 200, page(out))
	case "POST":
		fp.nextSeq++
		it := &fItem{
			ID: uuidFor("item", fp.nextSeq), Seq: fp.nextSeq, Priority: "none", State: fp.states[0].ID,
			Created: fp.now, Updated: fp.now, Activity: fp.now, Rel: map[string][]string{},
		}
		fp.items[it.ID] = it
		fp.applyFields(it, body)
		fp.reply(w, 201, fp.itemJSON(it))
	default:
		fp.reply(w, 405, nil)
	}
}

func (fp *fakePlane) applyFields(it *fItem, body map[string]any) {
	for k, v := range body {
		switch k {
		case "name":
			it.Name = v.(string)
		case "state":
			it.State = v.(string)
		case "priority":
			it.Priority = v.(string)
		case "labels":
			it.Labels = strList(v)
		case "assignees":
			it.Assignees = strList(v)
		case "parent":
			it.Parent, _ = v.(string)
		case "start_date":
			it.Start, _ = v.(string)
		case "target_date":
			it.Target, _ = v.(string)
		case "description_html":
			it.Desc = v.(string)
		default:
			fp.t.Errorf("fake: unexpected field %q in a work item write", k)
		}
	}
	it.Updated, it.Activity = fp.now, fp.now
}

func (fp *fakePlane) workItem(w http.ResponseWriter, method string, it *fItem, rest []string, body map[string]any) {
	switch {
	case len(rest) == 0 && method == "GET":
		fp.reply(w, 200, fp.itemJSON(it))
	case len(rest) == 0 && method == "PATCH":
		fp.applyFields(it, body)
		fp.reply(w, 200, fp.itemJSON(it))
	case rest[0] == "comments":
		fp.comments(w, method, it, rest[1:], body)
	case rest[0] == "relations":
		fp.relations(w, method, it, rest[1:], body)
	default:
		fp.reply(w, 404, map[string]string{"error": "no route"})
	}
}

func (fp *fakePlane) comments(w http.ResponseWriter, method string, it *fItem, rest []string, body map[string]any) {
	json := func(c *fComment) map[string]any {
		return map[string]any{"id": c.ID, "comment_html": c.HTML, "actor": c.Actor,
			"created_at": ts(c.Created), "updated_at": ts(c.Updated)}
	}
	switch {
	case method == "GET" && len(rest) == 0:
		var out []any
		for _, c := range it.Comments {
			out = append(out, json(c))
		}
		fp.reply(w, 200, page(out))
	case method == "POST" && len(rest) == 0:
		c := &fComment{ID: fp.uuid("comment"), HTML: body["comment_html"].(string), Actor: fp.members[0].ID,
			Created: fp.now, Updated: fp.now}
		it.Comments = append(it.Comments, c)
		it.Activity = fp.now // not updated_at
		fp.reply(w, 201, json(c))
	case method == "PATCH" && len(rest) == 1:
		for _, c := range it.Comments {
			if c.ID == rest[0] {
				c.HTML, c.Updated = body["comment_html"].(string), fp.now
				it.Activity = fp.now
				fp.reply(w, 200, json(c))
				return
			}
		}
		fp.reply(w, 404, nil)
	default:
		fp.reply(w, 404, nil)
	}
}

func (fp *fakePlane) relations(w http.ResponseWriter, method string, it *fItem, rest []string, body map[string]any) {
	switch {
	case method == "GET" && len(rest) == 0:
		out := map[string]any{}
		for _, typ := range item.RelationTypes {
			out[typ] = nonNil(it.Rel[typ])
		}
		fp.reply(w, 200, out)
	case method == "POST" && len(rest) == 0:
		typ := body["relation_type"].(string)
		for _, other := range strList(body["issues"]) {
			o := fp.items[other]
			if o == nil {
				fp.reply(w, 404, nil)
				return
			}
			if !slices.Contains(it.Rel[typ], other) {
				it.Rel[typ] = append(it.Rel[typ], other)
			}
			inv := item.Inverse[typ]
			if !slices.Contains(o.Rel[inv], it.ID) {
				o.Rel[inv] = append(o.Rel[inv], it.ID)
			}
			it.Activity, o.Activity = fp.now, fp.now // both items, not updated_at
		}
		fp.reply(w, 201, map[string]string{"message": "ok"})
	case method == "POST" && len(rest) == 1 && rest[0] == "remove":
		other := body["related_issue"].(string)
		o := fp.items[other]
		if o == nil {
			fp.reply(w, 404, nil)
			return
		}
		for typ := range it.Rel {
			it.Rel[typ] = slices.DeleteFunc(it.Rel[typ], func(s string) bool { return s == other })
		}
		for typ := range o.Rel {
			o.Rel[typ] = slices.DeleteFunc(o.Rel[typ], func(s string) bool { return s == it.ID })
		}
		it.Activity, o.Activity = fp.now, fp.now
		fp.reply(w, 204, nil)
	default:
		fp.reply(w, 404, nil)
	}
}

func (fp *fakePlane) moduleIssues(w http.ResponseWriter, method string, p []string, body map[string]any) {
	mod := p[1]
	switch {
	case method == "GET" && len(p) == 3:
		var out []any
		for _, it := range fp.sortedItems() {
			if slices.Contains(it.Modules, mod) {
				out = append(out, fp.itemJSON(it))
			}
		}
		fp.reply(w, 200, page(out))
	case method == "POST" && len(p) == 3:
		for _, id := range strList(body["issues"]) {
			if it := fp.items[id]; it != nil && !slices.Contains(it.Modules, mod) {
				it.Modules = append(it.Modules, mod)
				it.Activity = fp.now
			}
		}
		fp.reply(w, 201, map[string]string{"message": "ok"})
	case method == "DELETE" && len(p) == 4:
		if it := fp.items[p[3]]; it != nil {
			it.Modules = slices.DeleteFunc(it.Modules, func(s string) bool { return s == mod })
			it.Activity = fp.now
		}
		fp.reply(w, 204, nil)
	default:
		fp.reply(w, 404, nil)
	}
}

// ---------------------------------------------------------------------------
// The test environment: a sync directory, its database, and the fake server.

type env struct {
	t    *testing.T
	root string
	fp   *fakePlane
	cfg  store.Config
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, root: t.TempDir(), fp: newFakePlane(t)}
	e.cfg = store.Config{Workspace: wsName, Project: projectKey, ProjectID: projectID, APIBase: e.fp.apiBase(), Layout: "status"}
	if err := os.MkdirAll(filepath.Join(e.root, store.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(e.root, &e.cfg); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDB(context.Background(), e.root); err != nil {
		t.Fatal(err)
	}
	return e
}

// seedTwo adds two ordinary items and returns their identifiers.
func (e *env) seedTwo() (string, string) {
	a := e.fp.seed("First item", "Todo", func(it *fItem) {
		it.Priority = "high"
		it.Labels = []string{e.fp.labelID("bug")}
		it.Assignees = []string{e.fp.memberID("jane")}
		it.Desc = "<p>First description</p>"
	})
	b := e.fp.seed("Second item", "Done", func(it *fItem) { it.Desc = "<p>Second description</p>" })
	return a, b
}

type result struct {
	out, err string
	e        error
}

type opts struct{ dry, force bool }

// session runs fn as the CLI's withSession does: load, run, finish.
func (e *env) session(o opts, needsAPI bool, fn func(*Session) error) result {
	e.t.Helper()
	ctx := context.Background()
	cfg, err := store.LoadConfig(e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	db, err := store.OpenDB(ctx, e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	var out, errb bytes.Buffer
	s := &Session{Root: e.root, Cfg: cfg, DB: db, Dry: o.dry, Force: o.force, Out: &out, Err: &errb}
	if needsAPI {
		s.API = plane.New(cfg.APIBase, cfg.Workspace, "test-key")
	}
	if err := s.Load(ctx); err != nil {
		return result{out.String(), errb.String(), err}
	}
	if err := fn(s); err != nil {
		_ = s.Finish()
		return result{out.String(), errb.String(), err}
	}
	err = s.Finish()
	return result{out.String(), errb.String(), err}
}

func (e *env) run(o opts, mode Mode, items ...string) result {
	e.t.Helper()
	return e.session(o, true, func(s *Session) error { return s.Run(context.Background(), mode, items) })
}

func (e *env) pull(items ...string) result { e.t.Helper(); return e.run(opts{}, Pull, items...) }
func (e *env) push(items ...string) result { e.t.Helper(); return e.run(opts{}, Push, items...) }
func (e *env) sync(items ...string) result { e.t.Helper(); return e.run(opts{}, Sync, items...) }

func (e *env) status(items ...string) result {
	e.t.Helper()
	return e.session(opts{dry: true}, false, func(s *Session) error { return s.Status(items, false) })
}

func (e *env) resolve(items ...string) result {
	e.t.Helper()
	return e.session(opts{}, false, func(s *Session) error { return s.Resolve(context.Background(), items) })
}

func (e *env) fixRelations(dry bool) result {
	e.t.Helper()
	return e.session(opts{dry: dry}, false, func(s *Session) error {
		_, err := s.FixRelationships(context.Background())
		return err
	})
}

// ok fails the test unless the command succeeded.
func (r result) ok(t *testing.T) result {
	t.Helper()
	if r.e != nil {
		t.Fatalf("command failed: %v\n--- stdout\n%s\n--- stderr\n%s", r.e, r.out, r.err)
	}
	return r
}

// refused fails the test unless the command was refused, and that mentions want.
func (r result) refused(t *testing.T, want string) result {
	t.Helper()
	if r.e != ErrRefused {
		t.Fatalf("want ErrRefused, got %v\n--- stdout\n%s\n--- stderr\n%s", r.e, r.out, r.err)
	}
	if !strings.Contains(r.err, want) {
		t.Fatalf("stderr does not mention %q:\n%s", want, r.err)
	}
	return r
}

func (e *env) path(rel string) string { return filepath.Join(e.root, filepath.FromSlash(rel)) }

func (e *env) read(rel string) string {
	e.t.Helper()
	data, err := os.ReadFile(e.path(rel))
	if err != nil {
		e.t.Fatalf("reading %s: %v\n%s", rel, err, e.tree())
	}
	return string(data)
}

func (e *env) write(rel, content string) {
	e.t.Helper()
	p := e.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(e.path(rel))
	return err == nil
}

func (e *env) remove(rel string) {
	e.t.Helper()
	if err := os.Remove(e.path(rel)); err != nil {
		e.t.Fatal(err)
	}
}

// tree lists every file under the root except .plane, for failure messages.
func (e *env) tree() string {
	var files []string
	_ = filepath.WalkDir(e.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(p, store.Dir+string(filepath.Separator)) {
			rel, _ := filepath.Rel(e.root, p)
			files = append(files, rel)
		}
		return nil
	})
	return "files: " + strings.Join(files, ", ")
}

// edit rewrites an item file through its parsed form.
func (e *env) editItem(rel string, fn func(it *item.Item)) {
	e.t.Helper()
	it, err := item.Parse([]byte(e.read(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	fn(it)
	e.write(rel, string(item.Render(it)))
}

func (e *env) parse(rel string) *item.Item {
	e.t.Helper()
	it, err := item.Parse([]byte(e.read(rel)))
	if err != nil {
		e.t.Fatalf("%s: %v", rel, err)
	}
	return it
}

// row returns an item's bookkeeping row.
func (e *env) row(id string) *store.Row {
	e.t.Helper()
	db, err := store.OpenDB(context.Background(), e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Rows(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return rows[id]
}

func (e *env) rowCount() int {
	e.t.Helper()
	db, err := store.OpenDB(context.Background(), e.root)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	rows, _ := db.Rows(context.Background())
	return len(rows)
}

func methods(calls []call) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.Method+" "+c.Path)
	}
	return out
}

// saveCfg writes the environment's config again, after a test changed it.
func saveCfg(e *env) error { return store.SaveConfig(e.root, &e.cfg) }

// dropRows forgets items in meta.db, leaving their files as they are.
func dropRows(t *testing.T, e *env, ids ...string) {
	t.Helper()
	db, err := store.OpenDB(context.Background(), e.root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, id := range ids {
		if err := db.Delete(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
}

// find returns the path, relative to the root, of the one file with this name
// outside .plane, wherever the tool has put it.
func (e *env) find(name string) string {
	e.t.Helper()
	var found []string
	_ = filepath.WalkDir(e.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == name && !strings.Contains(p, store.Dir+string(filepath.Separator)) {
			rel, _ := filepath.Rel(e.root, p)
			found = append(found, rel)
		}
		return nil
	})
	if len(found) != 1 {
		e.t.Fatalf("want one file named %s, found %v", name, found)
	}
	return filepath.ToSlash(found[0])
}
