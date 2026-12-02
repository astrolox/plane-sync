package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/astrolox/plane-sync/internal/store"
)

type infoCmd struct{}

// Run shows where the settings come from. It reads no items and no meta.db,
// so it takes no lock.
func (c *infoCmd) Run(g *cli) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, dirSrc, err := store.ChooseDir(wd, g.Dir)
	if err != nil {
		return err
	}
	var rootErr error
	if root == "" {
		if root, err = store.FindRoot(wd); err != nil {
			return err
		}
		dirSrc.From = "the nearest directory with .plane/"
	} else {
		rootErr = store.CheckRoot(root, dirSrc)
	}
	_, keySrc, err := store.APIKey(wd, root)
	if errors.Is(err, store.ErrNoKey) {
		keySrc.From = "not set"
	} else if err != nil {
		return err
	}

	fmt.Printf("sync dir: %s\n", realPath(root))
	fmt.Printf("sync dir from: %s\n", dirSrc.From)
	fmt.Printf("api key from: %s\n", keySrc.From)

	var files []string
	used := map[string][]string{}
	for _, s := range []struct{ name, file string }{
		{store.DirVar, dirSrc.EnvFile},
		{store.KeyVar, keySrc.EnvFile},
	} {
		if s.file == "" {
			continue
		}
		path := realPath(s.file)
		if used[path] == nil {
			files = append(files, path)
		}
		used[path] = append(used[path], s.name)
	}
	if len(files) == 0 {
		fmt.Println("env file: none")
	}
	for _, f := range files {
		fmt.Printf("env file: %s (%s)\n", f, strings.Join(used[f], ", "))
	}
	return rootErr
}

// realPath resolves symlinks, keeping the path as it is if that fails (it
// need not exist).
func realPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}
