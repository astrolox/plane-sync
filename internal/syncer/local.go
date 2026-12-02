package syncer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/store"
)

// file is one item file.
type file struct {
	path   string
	data   []byte
	it     *item.Item // nil if the file does not parse
	id     string
	err    error
	onDisk bool // false until a file being created has been written
}

func (f *file) set(data []byte) {
	f.data = data
	f.it, f.err = item.Parse(data)
	if f.err == nil {
		f.id = f.it.ID
		return
	}
	if id := item.GuessID(data); id != "" {
		f.id = id
	}
}

type localFiles struct {
	byID    map[string]*file
	noID    []*file           // new items, and broken files with no readable id
	remotes map[string]string // identifier -> path of its .remote file
}

func scan(root string) (*localFiles, error) {
	l := &localFiles{byID: map[string]*file{}, remotes: map[string]string{}}
	err := store.Walk(root, func(path string) error {
		name := filepath.Base(path)
		if id, ok := strings.CutSuffix(name, ".md.remote"); ok && !strings.HasPrefix(name, ".") {
			l.remotes[id] = path
			return nil
		}
		if !strings.HasSuffix(name, ".md") || strings.HasPrefix(name, ".") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !item.LooksLikeItem(data) {
			return nil
		}
		f := &file{path: path, onDisk: true}
		f.set(data)
		if f.id == "" {
			l.noID = append(l.noID, f)
			return nil
		}
		if other := l.byID[f.id]; other != nil {
			return fmt.Errorf("two item files have id %s: %s and %s", f.id, other.path, path)
		}
		l.byID[f.id] = f
		return nil
	})
	return l, err
}

// ids returns the identifiers that have a file, in order.
func (l *localFiles) ids() []string {
	var out []string
	for id := range l.byID {
		out = append(out, id)
	}
	item.SortIdentifiers(out)
	return out
}

// organise moves every item file to the directory its contents say it belongs
// in, taking any .remote file along.
func (s *Session) organise() error {
	files := slices.Clone(s.local.noID)
	for _, id := range s.local.ids() {
		files = append(files, s.local.byID[id])
	}
	for _, f := range files {
		if f.err != nil || !f.onDisk {
			continue
		}
		if !s.Dry {
			if _, err := s.reread(f); err != nil {
				return err
			}
			if _, err := os.Lstat(f.path); errors.Is(err, fs.ErrNotExist) || f.err != nil {
				continue
			}
		}
		dir, err := item.Dir(s.Cfg.Layout, f.it)
		if err != nil {
			return err
		}
		name := filepath.Base(f.path)
		if f.id != "" {
			name = f.id + ".md"
		}
		target := filepath.Join(s.Root, dir, name)
		if target != f.path {
			moved, err := s.move(f.path, target)
			if err != nil {
				return err
			}
			if moved {
				f.path = target
			}
		}
		if remote := s.local.remotes[f.id]; f.id != "" && remote != "" && remote != f.path+".remote" {
			moved, err := s.move(remote, f.path+".remote")
			if err != nil {
				return err
			}
			if moved {
				s.local.remotes[f.id] = f.path + ".remote"
			}
		}
	}
	return nil
}

// move renames a file without ever replacing another.
func (s *Session) move(from, to string) (bool, error) {
	if _, err := os.Lstat(to); err == nil {
		s.warn("not moving %s: %s already exists", from, to)
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	s.did("move %s → %s", from, to)
	if s.Dry {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	if err := os.Rename(from, to); err != nil {
		return false, err
	}
	s.pruneDirs(filepath.Dir(from))
	return true, nil
}
