package store

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mkdir(t, root, Dir)
	return root
}

func TestConfigRoundTrip(t *testing.T) {
	root := newRoot(t)
	in := &Config{Workspace: "ws", Project: "EX", ProjectID: "uuid", APIBase: "https://api.plane.so/api/v1", Layout: "priority"}
	if err := SaveConfig(root, in); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *in {
		t.Errorf("got %+v, want %+v", got, in)
	}
}

func TestConfigDefaultsLayout(t *testing.T) {
	root := newRoot(t)
	write(t, filepath.Join(root, Dir, "config.yml"), "workspace: w\nproject: P\nproject_id: u\napi_base: http://x\n")
	c, err := LoadConfig(root)
	if err != nil || c.Layout != "status" {
		t.Errorf("got %+v %v", c, err)
	}
}

func TestConfigErrors(t *testing.T) {
	root := newRoot(t)
	path := filepath.Join(root, Dir, "config.yml")
	for name, content := range map[string]string{
		"missing fields": "workspace: w\n",
		"unknown field":  "workspace: w\nproject: P\nproject_id: u\napi_base: x\ncolour: red\n",
		"bad yaml":       "workspace: [\n",
	} {
		write(t, path, content)
		if _, err := LoadConfig(root); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	os.Remove(path)
	if _, err := LoadConfig(root); err == nil {
		t.Error("missing file: expected an error")
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new", "deeper", "f.md")
	if err := WriteFile(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("two")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "two" {
		t.Errorf("content = %q", got)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestWriteFileFailureLeavesOriginalAndNoTemp(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("permissions are not enforced for root")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "f.md")
	if err := WriteFile(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if err := WriteFile(path, []byte("new")); err == nil {
		t.Fatal("expected an error writing into a read-only directory")
	}
	os.Chmod(dir, 0o755)
	got, _ := os.ReadFile(path)
	if string(got) != "original" {
		t.Errorf("original was damaged: %q", got)
	}
}

func TestWalkSkipsHiddenAndNonRegular(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.md"), "x")
	write(t, filepath.Join(root, "todo", "b.md"), "x")
	write(t, filepath.Join(root, ".plane", "meta.db"), "x")
	write(t, filepath.Join(root, ".git", "HEAD"), "x")
	write(t, filepath.Join(root, "todo", ".hidden", "c.md"), "x")
	if err := os.Symlink(filepath.Join(root, "a.md"), filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := Walk(root, func(p string) error {
		rel, _ := filepath.Rel(root, p)
		got = append(got, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"a.md", filepath.Join("todo", "b.md")}; !slices.Equal(got, want) {
		t.Errorf("walked %v, want %v", got, want)
	}
}

func TestWalkStopsOnError(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a.md"), "x")
	write(t, filepath.Join(root, "b.md"), "x")
	n := 0
	err := Walk(root, func(string) error { n++; return fmt.Errorf("stop") })
	if err == nil || n != 1 {
		t.Errorf("err = %v after %d calls", err, n)
	}
}

func TestRemoveLeftovers(t *testing.T) {
	root := newRoot(t)
	ours := []string{
		filepath.Join(root, "todo", ".EX-1.md.tmp"),
		filepath.Join(root, "todo", ".EX-1.md.remote.tmp"),
		filepath.Join(root, Dir, ".config.yml.tmp"),
	}
	keep := []string{
		filepath.Join(root, "todo", "EX-2.md"),
		filepath.Join(root, "todo", ".notes.tmp"),
		filepath.Join(root, "todo", "x.tmp"),
		filepath.Join(root, "todo", ".other.md.tmp.bak"),
		filepath.Join(root, Dir, "meta.db"),
	}
	for _, p := range append(slices.Clone(ours), keep...) {
		write(t, p, "x")
	}
	if err := RemoveLeftovers(root); err != nil {
		t.Fatal(err)
	}
	for _, p := range ours {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s should have been removed", p)
		}
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s should have been kept: %v", p, err)
		}
	}
	if err := RemoveLeftovers(root); err != nil { // nothing left: still fine
		t.Error(err)
	}
}

func TestIsOurTmp(t *testing.T) {
	cases := map[string]bool{
		".EX-1.md.tmp":        true,
		".EX-1.md.remote.tmp": true,
		".config.yml.tmp":     true,
		"EX-1.md.tmp":         false,
		".EX-1.md":            false,
		".other.tmp":          false,
		".tmp":                false,
		"":                    false,
	}
	for name, want := range cases {
		if got := isOurTmp(name); got != want {
			t.Errorf("isOurTmp(%q) = %v, want %v", name, got, want)
		}
	}
}

// --- lock ---

func lockPath(root string) string { return filepath.Join(root, Dir, "lock") }

func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skipf("cannot run a process: %v", err)
	}
	return cmd.ProcessState.Pid()
}

func TestLockAndRelease(t *testing.T) {
	root := newRoot(t)
	release, err := Lock(root, func(string) { t.Error("unexpected notice") })
	if err != nil {
		t.Fatal(err)
	}
	pid, started, err := readLock(lockPath(root))
	if err != nil || pid != os.Getpid() || time.Since(started) > time.Minute {
		t.Errorf("lock file says pid %d started %v (%v)", pid, started, err)
	}
	release()
	if _, err := os.Stat(lockPath(root)); err == nil {
		t.Error("lock file remains after release")
	}
	again, err := Lock(root, nil)
	if err != nil {
		t.Fatalf("cannot lock again after release: %v", err)
	}
	again()
}

func TestLockRefusedWhileHeldByLiveProcess(t *testing.T) {
	root := newRoot(t)
	release, err := Lock(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = Lock(root, nil)
	if err == nil || !strings.Contains(err.Error(), "REFUSED") || !strings.Contains(err.Error(), fmt.Sprint(os.Getpid())) {
		t.Errorf("err = %v", err)
	}
	if _, serr := os.Stat(lockPath(root)); serr != nil {
		t.Error("a refused attempt removed the holder's lock")
	}
}

func TestStaleLockIsTakenOver(t *testing.T) {
	root := newRoot(t)
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	write(t, lockPath(root), fmt.Sprintf("pid: %d\nstarted: %s\n", deadPID(t), old))
	var notices []string
	release, err := Lock(root, func(s string) { notices = append(notices, s) })
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(notices) != 1 || !strings.Contains(notices[0], "stale") {
		t.Errorf("notices = %v", notices)
	}
	pid, _, _ := readLock(lockPath(root))
	if pid != os.Getpid() {
		t.Errorf("lock now held by %d", pid)
	}
}

func TestFreshOrUnreadableLockIsNotTaken(t *testing.T) {
	dead := deadPID(t)
	cases := map[string]string{
		"dead but recent": fmt.Sprintf("pid: %d\nstarted: %s\n", dead, time.Now().UTC().Format(time.RFC3339)),
		"garbage":         "not a lock file",
		"empty":           "",
		"no start time":   fmt.Sprintf("pid: %d\n", dead),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			root := newRoot(t)
			write(t, lockPath(root), content)
			_, err := Lock(root, func(string) { t.Error("must not remove it") })
			if err == nil || !strings.Contains(err.Error(), "too new or unreadable") {
				t.Errorf("err = %v", err)
			}
			if _, serr := os.Stat(lockPath(root)); serr != nil {
				t.Error("lock file was removed")
			}
		})
	}
}

// SPEC ".plane/lock": a dead holder's lock is stale only once `started` is
// more than 3 s ago; a start time in the future is never stale.
func TestLockStaleBoundary(t *testing.T) {
	dead := deadPID(t)
	at := func(d time.Duration) string {
		return fmt.Sprintf("pid: %d\nstarted: %s\n", dead, time.Now().Add(d).UTC().Format(time.RFC3339))
	}
	cases := []struct {
		name  string
		start string
		taken bool
	}{
		{"well past 3 s", at(-10 * time.Second), true},
		{"4 s ago", at(-4 * time.Second), true},
		{"1 s ago", at(-time.Second), false},
		{"1 hour in the future", at(time.Hour), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := newRoot(t)
			write(t, lockPath(root), c.start)
			notices := 0
			release, err := Lock(root, func(string) { notices++ })
			if c.taken {
				if err != nil || notices != 1 {
					t.Fatalf("err = %v, notices = %d: want the stale lock replaced and said so once", err, notices)
				}
				release()
				return
			}
			if err == nil || notices != 0 {
				t.Errorf("err = %v, notices = %d: want an error and the lock left alone", err, notices)
			}
			if _, serr := os.Stat(lockPath(root)); serr != nil {
				t.Error("lock file was removed")
			}
		})
	}
}

func TestLockWithoutPlaneDir(t *testing.T) {
	if _, err := Lock(t.TempDir(), nil); err == nil {
		t.Error("expected an error")
	}
}

// --- meta.db ---

func newDB(t *testing.T) (*DB, string) {
	t.Helper()
	root := newRoot(t)
	ctx := context.Background()
	if err := CreateDB(ctx, root); err != nil {
		t.Fatal(err)
	}
	db, err := OpenDB(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, root
}

func TestOpenDBMissing(t *testing.T) {
	_, err := OpenDB(context.Background(), newRoot(t))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("err = %v", err)
	}
}

func TestOpenDBWrongSchemaVersion(t *testing.T) {
	db, root := newDB(t)
	if _, err := db.sql.Exec(`UPDATE meta SET value = '99' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	_, err := OpenDB(context.Background(), root)
	if err == nil || !strings.Contains(err.Error(), "schema version 99") {
		t.Errorf("err = %v", err)
	}
}

func TestOpenDBNotADatabase(t *testing.T) {
	root := newRoot(t)
	write(t, dbPath(root), "this is not sqlite, not at all, but long enough to look like a header....")
	if _, err := OpenDB(context.Background(), root); err == nil {
		t.Error("expected an error")
	}
}

func TestCreateDBTwiceFails(t *testing.T) {
	_, root := newDB(t)
	if err := CreateDB(context.Background(), root); err == nil {
		t.Error("creating over an existing database should fail")
	}
}

func TestRows(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	rows, err := db.Rows(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("new database: %v %v", rows, err)
	}
	full := &Row{Identifier: "EX-1", UUID: "u1", Seen: "s", Wrote: "w", LocalHash: "h", Base: "b", ConflictSeen: "c"}
	bare := &Row{Identifier: "EX-2", UUID: "u2", Seen: "s2", LocalHash: "h2", Base: ""}
	for _, r := range []*Row{full, bare} {
		if err := db.Put(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = db.Rows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || *rows["EX-1"] != *full || *rows["EX-2"] != *bare {
		t.Errorf("rows = %+v %+v", rows["EX-1"], rows["EX-2"])
	}

	// Put replaces by identifier, and empty Wrote/ConflictSeen are stored as NULL.
	changed := *full
	changed.Seen, changed.Wrote, changed.ConflictSeen = "s9", "", ""
	if err := db.Put(ctx, &changed); err != nil {
		t.Fatal(err)
	}
	rows, _ = db.Rows(ctx)
	if len(rows) != 2 || *rows["EX-1"] != changed {
		t.Errorf("after replace: %+v", rows["EX-1"])
	}
	var nulls int
	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM items WHERE identifier = 'EX-1' AND wrote IS NULL AND conflict_seen IS NULL`).Scan(&nulls); err != nil || nulls != 1 {
		t.Errorf("empty values not stored as NULL (%d, %v)", nulls, err)
	}

	if err := db.Delete(ctx, "EX-1"); err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(ctx, "EX-404"); err != nil {
		t.Errorf("deleting an absent row: %v", err)
	}
	rows, _ = db.Rows(ctx)
	if len(rows) != 1 || rows["EX-2"] == nil {
		t.Errorf("after delete: %v", rows)
	}
}

// uuid is unique and Put is INSERT OR REPLACE, so a second identifier claiming
// the same uuid replaces the first row rather than leaving two.
func TestPutWithSameUUIDReplacesTheOtherRow(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	_ = db.Put(ctx, &Row{Identifier: "EX-1", UUID: "same", Seen: "s", LocalHash: "h", Base: "b"})
	if err := db.Put(ctx, &Row{Identifier: "EX-2", UUID: "same", Seen: "s", LocalHash: "h", Base: "b"}); err != nil {
		t.Fatal(err)
	}
	rows, _ := db.Rows(ctx)
	if len(rows) != 1 || rows["EX-2"] == nil {
		t.Errorf("rows = %v", rows)
	}
}

func TestPutRunsAfterCancel(t *testing.T) {
	db, _ := newDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := db.Put(ctx, &Row{Identifier: "EX-1", UUID: "u", Seen: "s", LocalHash: "h", Base: "b"}); err != nil {
		t.Errorf("Put must record work already done even if cancelled: %v", err)
	}
	if err := db.Delete(ctx, "EX-1"); err != nil {
		t.Errorf("Delete: %v", err)
	}
}

func TestNames(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	if got, err := db.Names(ctx, "state"); err != nil || len(got) != 0 {
		t.Fatalf("got %v %v", got, err)
	}
	if err := db.SaveNames(ctx, "state", map[string]string{"s1": "Todo", "s2": "Done"}, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveNames(ctx, "label", map[string]string{"l1": "bug"}, true); err != nil {
		t.Fatal(err)
	}

	// Without replace, existing entries stay and same-uuid entries are updated.
	if err := db.SaveNames(ctx, "state", map[string]string{"s2": "Finished", "s3": "Later"}, false); err != nil {
		t.Fatal(err)
	}
	got, _ := db.Names(ctx, "state")
	want := map[string]string{"s1": "Todo", "s2": "Finished", "s3": "Later"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("merge: got %v, want %v", got, want)
	}

	// With replace, only that kind is rewritten.
	if err := db.SaveNames(ctx, "state", map[string]string{"s9": "Only"}, true); err != nil {
		t.Fatal(err)
	}
	got, _ = db.Names(ctx, "state")
	if len(got) != 1 || got["s9"] != "Only" {
		t.Errorf("replace: got %v", got)
	}
	labels, _ := db.Names(ctx, "label")
	if len(labels) != 1 || labels["l1"] != "bug" {
		t.Errorf("another kind was touched: %v", labels)
	}
}

func TestDataSurvivesReopen(t *testing.T) {
	db, root := newDB(t)
	ctx := context.Background()
	_ = db.Put(ctx, &Row{Identifier: "EX-1", UUID: "u", Seen: "s", LocalHash: "h", Base: "b"})
	_ = db.SaveNames(ctx, "state", map[string]string{"s": "Todo"}, true)
	db.Close()
	db2, err := OpenDB(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	rows, _ := db2.Rows(ctx)
	names, _ := db2.Names(ctx, "state")
	if len(rows) != 1 || names["s"] != "Todo" {
		t.Errorf("rows %v names %v", rows, names)
	}
}
