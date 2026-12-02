package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// binary is the plane-sync program, built once for all the tests here.
var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "plane-sync-test-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "plane-sync")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		panic("building plane-sync: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fakeAPI serves one project, EX, with no work items.
func fakeAPI(t *testing.T) string { t.Helper(); return fakeAPIWith(t, nil) }

// fakeAPIWith is fakeAPI, calling hook (if not nil) for each authorised request.
func fakeAPIWith(t *testing.T, hook func(r *http.Request)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "good-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if hook != nil {
			hook(r)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspaces/myws/projects/":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{
				map[string]any{"id": "p-1", "identifier": "EX", "name": "Example"},
				map[string]any{"id": "p-2", "identifier": "OTHER", "name": "Other"},
			}})
		case "/api/v1/workspaces/myws/projects/p-1/work-items/":
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound) // including every other workspace
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/v1"
}

type out struct {
	stdout, stderr string
	code           int
}

// run starts plane-sync in dir with only the given environment.
func run(t *testing.T, dir string, env []string, args ...string) out {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "NO_COLOR=1"}, env...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("running plane-sync: %v", err)
	}
	return out{so.String(), se.String(), code}
}

func (o out) must(t *testing.T) out {
	t.Helper()
	if o.code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", o.code, o.stdout, o.stderr)
	}
	return o
}

func (o out) fails(t *testing.T, want string) out {
	t.Helper()
	if o.code == 0 {
		t.Fatalf("expected a failure\nstdout: %s\nstderr: %s", o.stdout, o.stderr)
	}
	if !strings.Contains(o.stdout+o.stderr, want) {
		t.Fatalf("output does not mention %q\nstdout: %s\nstderr: %s", want, o.stdout, o.stderr)
	}
	return o
}

// initialised returns a directory set up with plane-sync init.
func initialised(t *testing.T) (dir, api string) {
	t.Helper()
	dir, api = t.TempDir(), fakeAPI(t)
	run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "ex", "--api-base", api).must(t)
	return dir, api
}

func TestVersion(t *testing.T) {
	o := run(t, t.TempDir(), nil, "--version").must(t)
	if strings.TrimSpace(o.stdout) != version {
		t.Errorf("--version printed %q, want %q", o.stdout, version)
	}
	if !strings.HasPrefix(version, "v") {
		t.Errorf("version %q should start with v", version)
	}
}

func TestSkillIsTheEmbeddedFileAndNeedsNothing(t *testing.T) {
	want, err := os.ReadFile("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	// No command, no sync directory, no API key, no environment.
	o := run(t, t.TempDir(), nil, "--skill").must(t)
	if o.stdout != string(want) {
		t.Error("--skill output differs from SKILL.md")
	}
	if !strings.HasPrefix(o.stdout, "---\nname: plane-sync\ndescription: ") {
		t.Errorf("front matter: %.80q", o.stdout)
	}
}

// Every `plane-sync <command>` the skill file names must be a real command, so
// the file and the tool cannot drift apart unnoticed.
func TestSkillNamesOnlyRealCommands(t *testing.T) {
	skillText, _ := os.ReadFile("SKILL.md")
	real := map[string]bool{}
	for _, c := range []string{"init", "pull", "push", "sync", "status", "fix-relationships", "resolve", "info"} {
		real[c] = true
	}
	re := regexp.MustCompile("`plane-sync ([a-z][a-z-]*)")
	for _, m := range re.FindAllStringSubmatch(string(skillText), -1) {
		if !real[m[1]] {
			t.Errorf("SKILL.md names `plane-sync %s`, which is not a command", m[1])
		}
	}
}

func TestHelp(t *testing.T) {
	o := run(t, t.TempDir(), nil, "--help").must(t)
	for _, want := range []string{"--version", "--skill", "--dir", "init", "pull", "push", "sync", "status", "fix-relationships", "resolve", "info", "AI agents"} {
		if !strings.Contains(o.stdout, want) {
			t.Errorf("--help lacks %q:\n%s", want, o.stdout)
		}
	}
	for _, sub := range []string{"pull", "push", "sync"} {
		h := run(t, t.TempDir(), nil, sub, "--help").must(t).stdout
		if !strings.Contains(h, "--dry-run") {
			t.Errorf("%s --help lacks --dry-run:\n%s", sub, h)
		}
	}
	if h := run(t, t.TempDir(), nil, "push", "--help").must(t).stdout; !strings.Contains(h, "--force") {
		t.Errorf("push --help lacks --force")
	}
	if h := run(t, t.TempDir(), nil, "sync", "--help").must(t).stdout; strings.Contains(h, "--force") {
		t.Errorf("sync must not offer --force")
	}
}

func TestUsageErrors(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, nil).fails(t, "expected one of")
	run(t, dir, nil, "frobnicate").fails(t, "frobnicate")
	run(t, dir, nil, "init").fails(t, "--workspace")
	run(t, dir, nil, "init", "--workspace", "w", "--project", "P", "--layout", "weird").fails(t, "layout")
	run(t, dir, nil, "resolve").fails(t, "item")
}

func TestInit(t *testing.T) {
	dir, api := t.TempDir(), fakeAPI(t)

	o := run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "ex", "--layout", "priority", "--api-base", api).must(t)

	for _, want := range []string{"Initialised", ".plane/", "*.remote", "plane-sync pull"} {
		if !strings.Contains(o.stdout, want) {
			t.Errorf("init output lacks %q:\n%s", want, o.stdout)
		}
	}
	cfg, err := os.ReadFile(filepath.Join(dir, ".plane", "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"workspace: myws", "project: EX", "project_id: p-1", "layout: priority", "api_base: " + api} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config lacks %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(string(cfg), "good-key") {
		t.Error("the API key was written to config.yml")
	}
	if _, err := os.Stat(filepath.Join(dir, ".plane", "meta.db")); err != nil {
		t.Error("no meta.db")
	}
	if _, err := os.Stat(filepath.Join(dir, ".plane", "lock")); err == nil {
		t.Error("lock file left behind")
	}
}

func TestInitRefusals(t *testing.T) {
	key := []string{"PLANE_SO_API_KEY=good-key"}
	api := fakeAPI(t)
	args := func(extra ...string) []string {
		return append([]string{"init", "--workspace", "myws", "--project", "EX", "--api-base", api}, extra...)
	}

	t.Run("already initialised", func(t *testing.T) {
		dir, _ := initialised(t)
		before, _ := os.ReadFile(filepath.Join(dir, ".plane", "config.yml"))
		run(t, dir, key, args()...).fails(t, "already exists")
		after, _ := os.ReadFile(filepath.Join(dir, ".plane", "config.yml"))
		if string(before) != string(after) {
			t.Error("config was changed")
		}
	})
	t.Run("inside an initialised directory", func(t *testing.T) {
		dir, _ := initialised(t)
		sub := filepath.Join(dir, "sub")
		os.Mkdir(sub, 0o755)
		run(t, sub, key, args()...).fails(t, "already exists")
		if _, err := os.Stat(filepath.Join(sub, ".plane")); err == nil {
			t.Error("a nested .plane was created")
		}
	})
	t.Run("no API key", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, nil, args()...).fails(t, "PLANE_SO_API_KEY")
		if _, err := os.Stat(filepath.Join(dir, ".plane")); err == nil {
			t.Error(".plane was created without a key")
		}
	})
	t.Run("wrong key", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, []string{"PLANE_SO_API_KEY=bad"}, args()...).fails(t, "401")
		if _, err := os.Stat(filepath.Join(dir, ".plane")); err == nil {
			t.Error(".plane was created")
		}
	})
	t.Run("unknown workspace", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, key, "init", "--workspace", "nowhere", "--project", "EX", "--api-base", api).fails(t, `checking workspace "nowhere"`)
		if _, err := os.Stat(filepath.Join(dir, ".plane")); err == nil {
			t.Error(".plane was created")
		}
	})
	t.Run("unknown project", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir, key, "init", "--workspace", "myws", "--project", "NOPE", "--api-base", api).fails(t, "found: EX, OTHER")
		if _, err := os.Stat(filepath.Join(dir, ".plane")); err == nil {
			t.Error(".plane was created")
		}
	})
}

func TestInitWithDirCreatesIt(t *testing.T) {
	parent, api := t.TempDir(), fakeAPI(t)
	target := filepath.Join(parent, "plane-items")
	o := run(t, parent, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "EX", "--api-base", api, "--dir", target).must(t)
	if _, err := os.Stat(filepath.Join(target, ".plane", "config.yml")); err != nil {
		t.Errorf("not initialised in --dir: %v", err)
	}
	if !strings.Contains(o.stdout, "--dir "+target) {
		t.Errorf("next step does not repeat --dir:\n%s", o.stdout)
	}
	if !strings.Contains(o.stderr, "using "+target) {
		t.Errorf("no notice of the chosen directory:\n%s", o.stderr)
	}
}

func TestInitTakesTheKeyFromDotEnv(t *testing.T) {
	dir, api := t.TempDir(), fakeAPI(t)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("PLANE_SO_API_KEY=good-key\n"), 0o600)
	run(t, dir, nil, "init", "--workspace", "myws", "--project", "EX", "--api-base", api).must(t)
}

func TestInfo(t *testing.T) {
	dir, _ := initialised(t)

	o := run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "info").must(t)
	real, _ := filepath.EvalSymlinks(dir)
	for _, want := range []string{"sync dir: " + real, "sync dir from: the nearest directory with .plane/", "api key from: the environment", "env file: none"} {
		if !strings.Contains(o.stdout, want) {
			t.Errorf("info lacks %q:\n%s", want, o.stdout)
		}
	}
	if strings.Contains(o.stdout+o.stderr, "good-key") {
		t.Error("info printed the API key")
	}

	// A key in a .env: named by file, never shown.
	os.WriteFile(filepath.Join(dir, ".env"), []byte("PLANE_SO_API_KEY=secret-in-file\n"), 0o600)
	o = run(t, dir, nil, "info").must(t)
	if !strings.Contains(o.stdout, "env file: ") || !strings.Contains(o.stdout, "(PLANE_SO_API_KEY)") {
		t.Errorf("info:\n%s", o.stdout)
	}
	if strings.Contains(o.stdout+o.stderr, "secret-in-file") {
		t.Error("info printed the API key from .env")
	}

	// No key anywhere is reported, not an error.
	os.Remove(filepath.Join(dir, ".env"))
	if o := run(t, dir, nil, "info").must(t); !strings.Contains(o.stdout, "api key from: not set") {
		t.Errorf("info:\n%s", o.stdout)
	}
}

func TestInfoWithoutAnInitialisedDirectory(t *testing.T) {
	run(t, t.TempDir(), nil, "info").fails(t, "no .plane/")
}

func TestDirFromEnvironmentAndDotEnv(t *testing.T) {
	items, _ := initialised(t)
	code := t.TempDir()
	os.Mkdir(filepath.Join(code, "src"), 0o755)

	// From a .env in the code project, found from a subdirectory.
	os.WriteFile(filepath.Join(code, ".env"), []byte("PLANE_SYNC_DIR="+items+"\n"), 0o600)
	o := run(t, filepath.Join(code, "src"), nil, "status").must(t)
	if !strings.Contains(o.stdout, "no local changes") {
		t.Errorf("status:\n%s", o.stdout)
	}
	if !strings.Contains(o.stderr, "using "+items) || !strings.Contains(o.stderr, "PLANE_SYNC_DIR in "+filepath.Join(code, ".env")) {
		t.Errorf("no visible notice of where the directory came from:\n%s", o.stderr)
	}

	// The environment beats .env, and a directory without .plane/ is an error, not a search.
	empty := t.TempDir()
	run(t, code, []string{"PLANE_SYNC_DIR=" + empty}, "status").fails(t, "no .plane/ in "+empty)
	run(t, code, nil, "--dir", empty, "status").fails(t, "no .plane/ in "+empty)
	run(t, code, nil, "--dir", "", "status").fails(t, "--dir is empty")
}

func TestStatusNeedsNoKeyAndNoNetwork(t *testing.T) {
	dir, _ := initialised(t)
	os.WriteFile(filepath.Join(dir, "draft.md"), []byte("---\ntitle: A draft\nstate: Todo\n---\n"), 0o644)
	o := run(t, dir, nil, "status").must(t) // no key in the environment, and the fake API is not used
	if !strings.Contains(o.stdout, "new") || !strings.Contains(o.stdout, "draft.md") {
		t.Errorf("status:\n%s", o.stdout)
	}
}

func TestPullOnAnEmptyProject(t *testing.T) {
	dir, _ := initialised(t)
	o := run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "pull").must(t)
	if strings.TrimSpace(o.stdout) != "" {
		t.Errorf("stdout: %s", o.stdout)
	}
	run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "sync", "--dry-run").must(t)
	run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "push", "-n").must(t)
}

func TestPullWithoutKeyOrWithAWrongKey(t *testing.T) {
	dir, _ := initialised(t)
	run(t, dir, nil, "pull").fails(t, "PLANE_SO_API_KEY")
	o := run(t, dir, []string{"PLANE_SO_API_KEY=bad"}, "pull").fails(t, "401")
	if strings.Contains(o.stderr, "bad\n") && strings.Contains(o.stderr, "PLANE_SO_API_KEY=bad") {
		t.Error("the key was echoed")
	}
}

func TestRefusalExitsNonZero(t *testing.T) {
	dir, _ := initialised(t)
	o := run(t, dir, nil, "resolve", "EX-1").fails(t, "no conflict to resolve")
	if o.code != 1 {
		t.Errorf("exit code = %d, want 1", o.code)
	}
	if !strings.Contains(o.stderr, "1 refused or failed") {
		t.Errorf("no summary:\n%s", o.stderr)
	}
}

func TestIdentifiersAreUpperCased(t *testing.T) {
	dir, _ := initialised(t)
	run(t, dir, nil, "resolve", " ex-1 ").fails(t, "REFUSED EX-1:")
}

func TestFixRelationshipsRunsWithoutAKey(t *testing.T) {
	dir, _ := initialised(t)
	run(t, dir, nil, "fix-relationships", "-n").must(t)
}

func TestConcurrentRunIsRefused(t *testing.T) {
	dir, _ := initialised(t)
	// A lock held by this live test process.
	os.WriteFile(filepath.Join(dir, ".plane", "lock"), []byte("pid: "+strconv.Itoa(os.Getpid())+"\nstarted: 2026-01-01T00:00:00Z\n"), 0o644)
	run(t, dir, nil, "status").fails(t, "REFUSED: another plane-sync run")
}

func TestNoColourWhenNotATerminal(t *testing.T) {
	dir, _ := initialised(t)
	o := run(t, dir, nil, "resolve", "EX-1")
	if strings.Contains(o.stderr, "\x1b[") {
		t.Errorf("escape codes in redirected output: %q", o.stderr)
	}
}
