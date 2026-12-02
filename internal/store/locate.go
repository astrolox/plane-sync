package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

// The only two settings plane-sync takes from the environment and .env files.
const (
	DirVar = "PLANE_SYNC_DIR"
	KeyVar = "PLANE_SO_API_KEY"
)

// Source says where a setting came from. The zero value means none did.
type Source struct {
	From    string // for messages, such as "--dir"
	EnvFile string // the .env file that supplied it, if one did
}

// ChooseDir returns the sync directory named by --dir (flag, nil when not
// given), the environment or a .env at or above wd, in that order, and where
// the setting came from. Both results are zero when none names one.
func ChooseDir(wd string, flag *string) (dir string, src Source, err error) {
	if flag != nil {
		if *flag == "" {
			return "", src, errors.New("--dir is empty")
		}
		dir, err = resolveDir(wd, *flag)
		return dir, Source{From: "--dir"}, err
	}
	if v := os.Getenv(DirVar); v != "" {
		dir, err = resolveDir(wd, v)
		return dir, Source{From: DirVar + " in the environment"}, err
	}
	v, path, err := dotEnv(wd, DirVar)
	if err != nil || v == "" {
		return "", src, err
	}
	// Relative to the .env file, so it means the same from any subdirectory.
	dir, err = resolveDir(filepath.Dir(path), v)
	return dir, Source{From: DirVar + " in " + path, EnvFile: path}, err
}

func resolveDir(base, path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path), nil
}

// ErrNoKey means no source sets the API key.
var ErrNoKey = errors.New(KeyVar + " is not set")

// APIKey returns the key from the environment, the nearest .env at or above
// wd that sets it, or the sync directory's .env, in that order.
func APIKey(wd, root string) (string, Source, error) {
	if key := os.Getenv(KeyVar); key != "" {
		return key, Source{From: "the environment"}, nil
	}
	key, path, err := dotEnv(wd, KeyVar)
	if err != nil {
		return "", Source{}, err
	}
	if key == "" {
		path = filepath.Join(root, ".env")
		env, err := readEnv(path)
		if err != nil {
			return "", Source{}, err
		}
		key = env[KeyVar]
	}
	if key == "" {
		return "", Source{}, fmt.Errorf("%w (in the environment, in a .env at or above %s, or in %s)",
			ErrNoKey, wd, path)
	}
	return key, Source{From: path, EnvFile: path}, nil
}

// dotEnv returns the value of name from the nearest .env at or above start
// that sets it, and that file's path.
func dotEnv(start, name string) (value, path string, err error) {
	dir := start
	for {
		path = filepath.Join(dir, ".env")
		env, err := readEnv(path)
		if err != nil {
			return "", "", err
		}
		if v := env[name]; v != "" {
			return v, path, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", nil
		}
		dir = parent
	}
}

// readEnv parses a .env file. A missing file, or a directory of that name
// (some Python environments), has no settings.
func readEnv(path string) (map[string]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	env, err := godotenv.UnmarshalBytes(data)
	if err != nil {
		// The parser's message quotes the file, which may hold secrets.
		return nil, fmt.Errorf("%s: cannot parse it as a .env file", path)
	}
	return env, nil
}

// Locate returns the root to work on: exactly the chosen directory when there
// is one, otherwise the nearest one at or above wd. src is zero in the second
// case.
func Locate(wd string, flag *string) (root string, src Source, err error) {
	dir, src, err := ChooseDir(wd, flag)
	if err != nil {
		return "", src, err
	}
	if dir == "" {
		root, err = FindRoot(wd)
		return root, src, err
	}
	return dir, src, CheckRoot(dir, src)
}

// CheckRoot reports whether a chosen directory has .plane/.
func CheckRoot(dir string, src Source) error {
	info, err := os.Stat(filepath.Join(dir, Dir))
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return fmt.Errorf("no .plane/ in %s (from %s); check the path, or run plane-sync init with the same setting", dir, src.From)
	}
	return err
}
