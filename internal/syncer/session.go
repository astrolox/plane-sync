// Package syncer decides what has changed and moves items between Plane and
// local files. Every write goes through a Session method that honours dry run.
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/fatih/color"

	"github.com/astrolox/plane-sync/internal/diff"
	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

// ErrRefused means at least one item was refused or failed.
var ErrRefused = errors.New("some items were refused")

// Session is one run of one command against one root.
type Session struct {
	Root  string
	Cfg   *store.Config
	DB    *store.DB
	API   *plane.Client // nil for commands that make no API calls
	Dry   bool
	Force bool
	Out   io.Writer
	Err   io.Writer

	rows     map[string]*store.Row
	local    *localFiles
	remote   *remote
	problems []string
}

// Load reads the database and the item files. Leftover .tmp files are removed
// first, except on a dry run.
func (s *Session) Load(ctx context.Context) error {
	if !s.Dry {
		if err := store.RemoveLeftovers(s.Root); err != nil {
			return fmt.Errorf("removing leftover .tmp files: %w", err)
		}
	}
	rows, err := s.DB.Rows(ctx)
	if err != nil {
		return fmt.Errorf("reading meta.db: %w", err)
	}
	s.rows = rows
	s.local, err = scan(s.Root)
	return err
}

// Finish prints the summary of refusals and returns ErrRefused if any.
func (s *Session) Finish() error {
	if len(s.problems) == 0 {
		return nil
	}
	red := color.New(color.FgRed, color.Bold)
	_, _ = red.Fprintf(s.Err, "\n%d refused or failed:\n", len(s.problems))
	for _, p := range s.problems {
		_, _ = red.Fprintf(s.Err, "  %s\n", p)
	}
	return ErrRefused
}

func (s *Session) say(format string, args ...any) { fmt.Fprintf(s.Out, format+"\n", args...) }

// did reports a write: what was done, or on a dry run what would be.
func (s *Session) did(format string, args ...any) {
	prefix := ""
	if s.Dry {
		prefix = "would: "
	}
	s.say(prefix+format, args...)
}

func (s *Session) warn(format string, args ...any) {
	_, _ = color.New(color.FgYellow).Fprintf(s.Err, "warning: "+format+"\n", args...)
}

// refuse reports a refusal or failure loudly; detail is printed once, the
// summary line is repeated at the end.
func (s *Session) refuse(summary, detail string) {
	s.problems = append(s.problems, summary)
	_, _ = color.New(color.FgRed, color.Bold).Fprintln(s.Err, summary)
	if detail != "" {
		_, _ = color.New(color.FgRed).Fprintln(s.Err, strings.TrimRight(detail, "\n"))
	}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// reread returns a file's content as it is now, so that edits made during a
// long run are seen. nil means the file is gone.
func (s *Session) reread(f *file) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	if s.Dry {
		return f.data, nil // includes what earlier steps would have written
	}
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.set(data)
	return data, nil
}

// writeItem writes an item file, updating the in-memory view.
func (s *Session) writeItem(f *file, data []byte) error {
	old := f.data
	created := !f.onDisk
	if !created && string(old) == string(data) {
		return nil
	}
	if s.Dry {
		if created {
			s.did("create %s", f.path)
		} else {
			s.did("write %s", f.path)
			fmt.Fprint(s.Out, diff.Unified("current", "new", string(old), string(data)))
		}
	} else if err := store.WriteFile(f.path, data); err != nil {
		return err
	}
	f.set(data)
	f.onDisk = true
	return nil
}

// newFile prepares a file that does not exist yet at the layout's path.
func (s *Session) newFile(identifier string, it *item.Item) (*file, error) {
	dir, err := item.Dir(s.Cfg.Layout, it)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(s.Root, dir, identifier+".md")
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s already exists and is not this item's file; move it away first", path)
	}
	return &file{path: path}, nil
}

func (s *Session) removeFile(path string) error {
	s.did("delete %s", path)
	if s.Dry {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.pruneDirs(filepath.Dir(path))
	return nil
}

// pruneDirs removes directories the tool has just emptied.
func (s *Session) pruneDirs(dir string) {
	for dir != s.Root && strings.HasPrefix(dir, s.Root) {
		if os.Remove(dir) != nil { // fails unless empty
			return
		}
		dir = filepath.Dir(dir)
	}
}

func (s *Session) writeRemote(identifier string, f *file, data []byte) (string, error) {
	path := f.path + ".remote"
	if old := s.local.remotes[identifier]; old != "" && old != path {
		if err := s.removeFile(old); err != nil {
			return "", err
		}
	}
	s.did("write %s", path)
	if !s.Dry {
		if err := store.WriteFile(path, data); err != nil {
			return "", err
		}
	}
	s.local.remotes[identifier] = path
	return path, nil
}

func (s *Session) dropRemote(identifier string) error {
	path := s.local.remotes[identifier]
	if path == "" {
		return nil
	}
	delete(s.local.remotes, identifier)
	return s.removeFile(path)
}

func (s *Session) putRow(ctx context.Context, r *store.Row) error {
	s.rows[r.Identifier] = r
	if s.Dry {
		return nil
	}
	return s.DB.Put(ctx, r)
}

func (s *Session) deleteRow(ctx context.Context, identifier string) error {
	delete(s.rows, identifier)
	if s.Dry {
		return nil
	}
	return s.DB.Delete(ctx, identifier)
}

// record marks data as the last synced content of an item that is no longer
// (or was not) in conflict.
func (s *Session) record(ctx context.Context, r *store.Row, data []byte) error {
	r.Base, r.LocalHash, r.ConflictSeen = string(data), hashOf(data), ""
	if err := s.putRow(ctx, r); err != nil {
		return err
	}
	return s.dropRemote(r.Identifier)
}
