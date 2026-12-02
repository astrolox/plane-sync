package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
)

type initCmd struct {
	Workspace string `required:"" help:"Workspace slug."`
	Project   string `required:"" help:"Project identifier such as EXAMPLE."`
	Layout    string `enum:"status,priority,due-date" default:"status" help:"How files are organised (${enum})."`
	APIBase   string `name:"api-base" default:"${apibase}" help:"API base URL."`
}

// Run creates .plane/. Everything is checked before anything is written.
func (c *initCmd) Run(ctx context.Context, g *cli) (err error) {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	target, src, err := store.ChooseDir(wd, g.Dir)
	if err != nil {
		return err
	}
	if target == "" {
		target = wd
	}
	locationNotice(target, src)
	if root, err := store.FindRoot(target); err == nil {
		return fmt.Errorf("REFUSED: %s already exists", filepath.Join(root, store.Dir))
	} else if !errors.Is(err, store.ErrNoRoot) {
		return err
	}
	key, _, err := store.APIKey(wd, target)
	if err != nil {
		return err
	}
	projects, err := plane.New(c.APIBase, c.Workspace, key).Projects(ctx)
	if err != nil {
		return fmt.Errorf("checking workspace %q: %w", c.Workspace, err)
	}
	cfg := &store.Config{Workspace: c.Workspace, APIBase: c.APIBase, Layout: c.Layout}
	var known []string
	for _, p := range projects {
		known = append(known, p.Identifier)
		if strings.EqualFold(p.Identifier, c.Project) {
			cfg.Project, cfg.ProjectID = p.Identifier, p.ID
		}
	}
	if cfg.ProjectID == "" {
		return fmt.Errorf("workspace %q has no project %q (found: %s)", c.Workspace, c.Project, strings.Join(known, ", "))
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	dir := filepath.Join(target, store.Dir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir) // made just above
		}
	}()
	release, err := store.Lock(target, notice)
	if err != nil {
		return err
	}
	defer release()
	if err := store.SaveConfig(target, cfg); err != nil {
		return err
	}
	if err := store.CreateDB(ctx, target); err != nil {
		return err
	}
	fmt.Printf("Initialised %s for %s/%s.\n\n", dir, cfg.Workspace, cfg.Project)
	fmt.Println("If this directory is tracked by git, add these lines to its .gitignore:")
	fmt.Println("  .plane/")
	fmt.Println("  *.remote")
	fmt.Println("(and .env, if you keep the API key there)")
	if g.Dir != nil {
		fmt.Printf("\nNext: plane-sync pull --dir %s\n", target)
	} else {
		fmt.Println("\nNext: plane-sync pull")
	}
	return nil
}
