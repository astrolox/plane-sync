package main

import (
	"bytes"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func lockPath(dir string) string { return filepath.Join(dir, ".plane", "lock") }

// leftovers lists any temporary file the tool left under dir.
func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), ".") && strings.HasSuffix(d.Name(), ".tmp") {
			found = append(found, p)
		}
		return nil
	})
	return found
}

// SPEC "Output and exit status": an interrupted run (Ctrl-C or termination)
// stops cleanly, releases the lock and exits 130.
func TestInterruptedRunStopsCleanlyAndExits130(t *testing.T) {
	for name, sig := range map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			api := fakeAPIWith(t, func(r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/work-items/") {
					once.Do(func() { close(reached) })
					select { // the request stays unanswered until the client gives up
					case <-release:
					case <-r.Context().Done():
					}
				}
			})
			t.Cleanup(func() { close(release) })
			dir := t.TempDir()
			run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "ex", "--api-base", api).must(t)

			cmd := exec.Command(binary, "pull")
			cmd.Dir = dir
			cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "NO_COLOR=1", "PLANE_SO_API_KEY=good-key"}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-reached:
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the run never reached the request\n%s", stderr.String())
			}
			if _, err := os.Stat(lockPath(dir)); err != nil {
				t.Error("the run holds no lock while it is working")
			}

			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("the run did not stop after %s\n%s", name, stderr.String())
			}

			if code := cmd.ProcessState.ExitCode(); code != 130 {
				t.Errorf("exit status = %d, want 130\n%s", code, stderr.String())
			}
			if _, err := os.Stat(lockPath(dir)); err == nil {
				t.Error("the lock was not released")
			}
			if l := leftovers(t, dir); len(l) != 0 {
				t.Errorf("temporary files left: %v", l)
			}
			if !strings.Contains(stderr.String(), "interrupted") {
				t.Errorf("stderr does not say the run was interrupted:\n%s", stderr.String())
			}
		})
	}
}

// SPEC ".plane/lock": every command except info takes the lock, dry runs
// included, and releases it when done.
func TestDryRunTakesAndReleasesTheLock(t *testing.T) {
	dir := t.TempDir()
	var held atomic.Bool
	api := fakeAPIWith(t, func(r *http.Request) {
		if _, err := os.Stat(lockPath(dir)); err == nil {
			held.Store(true)
		}
	})
	run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "ex", "--api-base", api).must(t)

	run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "pull", "-n").must(t)

	if !held.Load() {
		t.Error("a dry run did not hold the lock while it read from Plane")
	}
	if _, err := os.Stat(lockPath(dir)); err == nil {
		t.Error("the dry run left the lock behind")
	}
}

func TestEveryCommandButInfoIsRefusedWhileAnotherRunHoldsTheLock(t *testing.T) {
	dir, _ := initialised(t)
	live := "pid: " + strconv.Itoa(os.Getpid()) + "\nstarted: 2026-01-01T00:00:00Z\n"
	key := []string{"PLANE_SO_API_KEY=good-key"}
	for _, args := range [][]string{
		{"pull", "-n"}, {"push", "-n"}, {"sync", "-n"}, {"status"}, {"fix-relationships", "-n"}, {"resolve", "EX-1", "-n"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if err := os.WriteFile(lockPath(dir), []byte(live), 0o644); err != nil {
				t.Fatal(err)
			}
			run(t, dir, key, args...).fails(t, "REFUSED: another plane-sync run")
			if b, err := os.ReadFile(lockPath(dir)); err != nil || string(b) != live {
				t.Error("the other run's lock was disturbed")
			}
		})
	}
	// info takes no lock.
	if err := os.WriteFile(lockPath(dir), []byte(live), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, nil, "info").must(t)
	os.Remove(lockPath(dir))
}

// SPEC "init": it prints the lines a git-tracked directory should ignore, and
// does not edit .gitignore.
func TestInitPrintsGitignoreLinesButDoesNotEditGitignore(t *testing.T) {
	dir, api := t.TempDir(), fakeAPI(t)
	gi := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(gi, []byte("node_modules\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	o := run(t, dir, []string{"PLANE_SO_API_KEY=good-key"}, "init", "--workspace", "myws", "--project", "ex", "--api-base", api).must(t)

	for _, want := range []string{".gitignore", "  .plane/", "  *.remote", ".env"} {
		if !strings.Contains(o.stdout, want) {
			t.Errorf("init output lacks %q:\n%s", want, o.stdout)
		}
	}
	if b, _ := os.ReadFile(gi); string(b) != "node_modules\n" {
		t.Errorf(".gitignore was edited: %q", b)
	}
}

// SPEC "Choosing the sync directory": a PLANE_SYNC_DIR left in the environment
// overrides the project's .env, and the run says which it used.
func TestEnvironmentOverridesDotEnvAndTheNoticeSaysSo(t *testing.T) {
	fromDotEnv, _ := initialised(t)
	fromEnv, _ := initialised(t)
	code := t.TempDir()
	if err := os.WriteFile(filepath.Join(code, ".env"), []byte("PLANE_SYNC_DIR="+fromDotEnv+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	o := run(t, code, []string{"PLANE_SYNC_DIR=" + fromEnv}, "status").must(t)

	if !strings.Contains(o.stderr, "using "+fromEnv) || !strings.Contains(o.stderr, "PLANE_SYNC_DIR in the environment") {
		t.Errorf("notice does not name the environment:\n%s", o.stderr)
	}
	if strings.Contains(o.stderr, fromDotEnv) {
		t.Errorf("notice mentions the directory that lost:\n%s", o.stderr)
	}
}
