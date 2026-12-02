// Package store is everything plane-sync keeps on disk besides the meaning of
// item files: configuration, the lock, meta.db and atomic file writes.
package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Dir is the name of the directory that marks a root.
const Dir = ".plane"

// Config is .plane/config.yml.
type Config struct {
	Workspace string `yaml:"workspace"`
	Project   string `yaml:"project"`
	ProjectID string `yaml:"project_id"`
	APIBase   string `yaml:"api_base"`
	Layout    string `yaml:"layout"`
}

// FindRoot returns the nearest ancestor of start containing .plane/.
func FindRoot(start string) (string, error) {
	dir := start
	for {
		info, err := os.Stat(filepath.Join(dir, Dir))
		if err == nil && info.IsDir() {
			return dir, nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoRoot
		}
		dir = parent
	}
}

// ErrNoRoot means no directory above has .plane/.
var ErrNoRoot = errors.New("no .plane/ here or in any parent directory (set --dir or PLANE_SYNC_DIR, or run plane-sync init)")

// LoadConfig reads .plane/config.yml.
func LoadConfig(root string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(root, Dir, "config.yml"))
	if err != nil {
		return nil, err
	}
	var c Config
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config.yml: %w", err)
	}
	if c.Workspace == "" || c.Project == "" || c.ProjectID == "" || c.APIBase == "" {
		return nil, fmt.Errorf("config.yml: workspace, project, project_id and api_base are required")
	}
	if c.Layout == "" {
		c.Layout = "status"
	}
	return &c, nil
}

// SaveConfig writes .plane/config.yml.
func SaveConfig(root string, c *Config) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return WriteFile(filepath.Join(root, Dir, "config.yml"), data)
}

// WriteFile replaces path in one step: it writes .NAME.tmp beside it, then
// renames. Missing directories are created.
func WriteFile(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Walk calls fn for every regular file under root, skipping hidden
// directories (.plane, .git, ...). Symlinks are not followed.
func Walk(root string, fn func(path string) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return fn(path)
	})
}

func isOurTmp(name string) bool {
	inner, ok := strings.CutPrefix(name, ".")
	if !ok {
		return false
	}
	inner, ok = strings.CutSuffix(inner, ".tmp")
	return ok && (strings.HasSuffix(inner, ".md") || strings.HasSuffix(inner, ".md.remote") || inner == "config.yml")
}

// RemoveLeftovers deletes .tmp files left by an interrupted run.
func RemoveLeftovers(root string) error {
	var found []string
	err := Walk(root, func(path string) error {
		if isOurTmp(filepath.Base(path)) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	found = append(found, filepath.Join(root, Dir, ".config.yml.tmp"))
	for _, p := range slices.Compact(found) {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
