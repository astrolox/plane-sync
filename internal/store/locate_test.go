package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// clean removes the two settings from the environment for the test.
func clean(t *testing.T) {
	t.Helper()
	t.Setenv(DirVar, "")
	t.Setenv(KeyVar, "")
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ptr(s string) *string { return &s }

func TestChooseDirNothingSet(t *testing.T) {
	clean(t)
	dir, src, err := ChooseDir(t.TempDir(), nil)
	if err != nil || dir != "" || src != (Source{}) {
		t.Errorf("got %q %+v %v", dir, src, err)
	}
}

func TestChooseDirFlag(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	t.Setenv(DirVar, "/from/env")

	dir, src, err := ChooseDir(wd, ptr("sub/dir"))
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(wd, "sub", "dir") || src.From != "--dir" {
		t.Errorf("got %q %+v", dir, src)
	}
	dir, _, _ = ChooseDir(wd, ptr("/abs/path/../x"))
	if dir != "/abs/x" {
		t.Errorf("dir = %q", dir)
	}
	if _, _, err := ChooseDir(wd, ptr("")); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty --dir: err = %v", err)
	}
}

func TestChooseDirEnvironment(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	write(t, filepath.Join(wd, ".env"), DirVar+"=/from/dotenv\n")
	t.Setenv(DirVar, "rel/env")

	dir, src, err := ChooseDir(wd, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The environment beats a .env, and a relative path starts at the working directory.
	if dir != filepath.Join(wd, "rel", "env") || !strings.Contains(src.From, "environment") || src.EnvFile != "" {
		t.Errorf("got %q %+v", dir, src)
	}
}

func TestChooseDirDotEnvRelativeToTheFile(t *testing.T) {
	clean(t)
	top := t.TempDir()
	write(t, filepath.Join(top, ".env"), DirVar+"=../my-app-plane\n")
	deep := mkdir(t, top, "src", "pkg")

	dir, src, err := ChooseDir(deep, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(top), "my-app-plane"); dir != want {
		t.Errorf("dir = %q, want %q", dir, want)
	}
	if src.EnvFile != filepath.Join(top, ".env") || !strings.Contains(src.From, src.EnvFile) {
		t.Errorf("src = %+v", src)
	}
}

func TestChooseDirNearestDotEnvThatSetsIt(t *testing.T) {
	clean(t)
	top := t.TempDir()
	write(t, filepath.Join(top, ".env"), DirVar+"=far\n")
	mid := mkdir(t, top, "mid")
	write(t, filepath.Join(mid, ".env"), "OTHER=1\n") // does not set it: keep looking
	wd := mkdir(t, mid, "wd")

	dir, _, err := ChooseDir(wd, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(top, "far") {
		t.Errorf("dir = %q", dir)
	}

	write(t, filepath.Join(mid, ".env"), DirVar+"=near\n")
	dir, _, _ = ChooseDir(wd, nil)
	if dir != filepath.Join(mid, "near") {
		t.Errorf("dir = %q", dir)
	}
}

func TestChooseDirHome(t *testing.T) {
	clean(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, _, err := ChooseDir(t.TempDir(), ptr("~/plane"))
	if err != nil || dir != filepath.Join(home, "plane") {
		t.Errorf("got %q %v", dir, err)
	}
	dir, _, _ = ChooseDir(t.TempDir(), ptr("~"))
	if dir != home {
		t.Errorf("got %q", dir)
	}
	// ~user and ~x are not expanded.
	wd := t.TempDir()
	dir, _, _ = ChooseDir(wd, ptr("~other/x"))
	if dir != filepath.Join(wd, "~other", "x") {
		t.Errorf("got %q", dir)
	}
}

func TestChooseDirDoesNotExpandShellVariables(t *testing.T) {
	clean(t)
	t.Setenv("SOMEWHERE", "/nope")
	wd := t.TempDir()
	dir, _, _ := ChooseDir(wd, ptr("$SOMEWHERE/x"))
	if dir != filepath.Join(wd, "$SOMEWHERE", "x") {
		t.Errorf("got %q", dir)
	}
}

func TestEmptyDotEnvValueCountsAsUnset(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	write(t, filepath.Join(wd, ".env"), DirVar+"=\n")
	dir, src, err := ChooseDir(wd, nil)
	if err != nil || dir != "" || src != (Source{}) {
		t.Errorf("got %q %+v %v", dir, src, err)
	}
}

func TestUnparsableDotEnvIsAnErrorThatDoesNotLeakContents(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	write(t, filepath.Join(wd, ".env"), "SECRET_TOKEN='unterminated\n")
	_, _, err := ChooseDir(wd, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "SECRET_TOKEN") || strings.Contains(err.Error(), "unterminated") {
		t.Errorf("error leaks the file's contents: %v", err)
	}
	if !strings.Contains(err.Error(), filepath.Join(wd, ".env")) {
		t.Errorf("error does not name the file: %v", err)
	}
}

func TestDotEnvDirectoryIsIgnored(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	mkdir(t, wd, ".env") // a Python virtualenv, say
	dir, _, err := ChooseDir(wd, nil)
	if err != nil || dir != "" {
		t.Errorf("got %q %v", dir, err)
	}
}

func TestAPIKeyOrder(t *testing.T) {
	clean(t)
	top := t.TempDir()
	root := mkdir(t, top, "plane")
	wd := mkdir(t, top, "code", "sub")
	write(t, filepath.Join(root, ".env"), KeyVar+"=from-root\n")

	key, src, err := APIKey(wd, root)
	if err != nil || key != "from-root" || src.EnvFile != filepath.Join(root, ".env") {
		t.Errorf("root .env: %q %+v %v", key, src, err)
	}

	write(t, filepath.Join(top, ".env"), KeyVar+"=from-above\n")
	key, src, _ = APIKey(wd, root)
	if key != "from-above" || src.EnvFile != filepath.Join(top, ".env") {
		t.Errorf("nearest .env: %q %+v", key, src)
	}

	t.Setenv(KeyVar, "from-env")
	key, src, _ = APIKey(wd, root)
	if key != "from-env" || src.From != "the environment" || src.EnvFile != "" {
		t.Errorf("environment: %q %+v", key, src)
	}
}

func TestAPIKeyMissing(t *testing.T) {
	clean(t)
	root := t.TempDir()
	_, _, err := APIKey(t.TempDir(), root)
	if !errors.Is(err, ErrNoKey) {
		t.Errorf("err = %v", err)
	}
}

func TestAPIKeyOnlyTakesTheTwoSettings(t *testing.T) {
	clean(t)
	wd := t.TempDir()
	write(t, filepath.Join(wd, ".env"), "PLANE_TEST_OTHER=leak\n"+KeyVar+"=k\n")
	if _, _, err := APIKey(wd, wd); err != nil {
		t.Fatal(err)
	}
	if v, ok := os.LookupEnv("PLANE_TEST_OTHER"); ok {
		t.Errorf("a .env setting leaked into the environment: %q", v)
	}
}

func TestFindRoot(t *testing.T) {
	top := t.TempDir()
	mkdir(t, top, Dir)
	deep := mkdir(t, top, "a", "b")
	got, err := FindRoot(deep)
	if err != nil || got != top {
		t.Errorf("got %q %v", got, err)
	}
	// A file named .plane is not a root.
	other := t.TempDir()
	write(t, filepath.Join(other, Dir), "x")
	if got, err := FindRoot(other); err == nil && got == other {
		t.Errorf("a file was taken as a root")
	}
}

func TestFindRootNone(t *testing.T) {
	// Skip when the temp directory sits under a directory that is itself a root.
	if _, err := FindRoot(t.TempDir()); !errors.Is(err, ErrNoRoot) {
		t.Skipf("a parent of the temp directory has .plane/: %v", err)
	}
}

func TestLocate(t *testing.T) {
	clean(t)
	root := t.TempDir()
	mkdir(t, root, Dir)
	sub := mkdir(t, root, "todo")

	got, src, err := Locate(sub, nil)
	if err != nil || got != root || src != (Source{}) {
		t.Errorf("search upward: %q %+v %v", got, src, err)
	}

	got, src, err = Locate(t.TempDir(), ptr(root))
	if err != nil || got != root || src.From != "--dir" {
		t.Errorf("--dir: %q %+v %v", got, src, err)
	}

	// With a chosen directory there is no guessing: parents are not searched.
	child := mkdir(t, root, "child")
	_, _, err = Locate(root, ptr(child))
	if err == nil || !strings.Contains(err.Error(), "no .plane/") || !strings.Contains(err.Error(), "--dir") {
		t.Errorf("err = %v", err)
	}
}
