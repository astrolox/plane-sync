// Command plane-sync copies Plane work items to and from markdown files.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/MatusOllah/slogcolor"
	"github.com/alecthomas/kong"
	"github.com/fatih/color"
	"github.com/mattn/go-isatty"

	"github.com/astrolox/plane-sync/internal/item"
	"github.com/astrolox/plane-sync/internal/plane"
	"github.com/astrolox/plane-sync/internal/store"
	"github.com/astrolox/plane-sync/internal/syncer"
)

// version is what --version prints.
const version = "v0.2.0"

type cli struct {
	Version kong.VersionFlag `help:"Print the version."`
	Skill   skillFlag        `help:"Print a SKILL.md that tells an AI agent how to use plane-sync."`
	Dir     *string          `placeholder:"PATH" help:"Sync directory. Default: PLANE_SYNC_DIR (environment, then .env), else the nearest directory with .plane/."`

	Init             initCmd    `cmd:"" help:"Set up a sync directory for one Plane project."`
	Pull             pullCmd    `cmd:"" help:"Copy changes from Plane to files."`
	Push             pushCmd    `cmd:"" help:"Copy changes from files to Plane."`
	Sync             syncCmd    `cmd:"" help:"Pull what changed only on Plane, push what changed only here."`
	Status           statusCmd  `cmd:"" help:"Show local changes (no API calls)."`
	FixRelationships fixCmd     `cmd:"" help:"Make relations agree across local files (no API calls)."`
	Resolve          resolveCmd `cmd:"" help:"Mark conflicts as merged by hand (no API calls)."`
	Info             infoCmd    `cmd:"" help:"Show which directory and .env files are used (no API calls)."`
}

type items struct {
	Items []string `arg:"" optional:"" name:"item" help:"Items such as EXAMPLE-21. Default: all."`
}

type dry struct {
	DryRun bool `short:"n" help:"Report what would be written, and write nothing."`
}

type force struct {
	Force bool `short:"f" help:"Complete refused operations, overwriting the other side."`
}

type pullCmd struct {
	items
	force
	dry
}

type pushCmd struct {
	items
	force
	dry
}

type syncCmd struct {
	items
	dry
}

type statusCmd struct {
	items
	Diff bool `help:"Show changes since the last sync."`
}

type fixCmd struct{ dry }

type resolveCmd struct {
	Items []string `arg:"" name:"item" help:"Items whose .remote file has been merged."`
	dry
}

//go:embed SKILL.md
var skill string

// skillFlag prints the skill file and exits. Like kong's version flag, it
// needs no command.
type skillFlag bool

func (skillFlag) BeforeReset(app *kong.Kong) error {
	if _, err := fmt.Fprint(app.Stdout, skill); err != nil {
		return err
	}
	app.Exit(0)
	return nil
}

func identifiers(in []string) []string {
	var out []string
	for _, s := range in {
		out = append(out, strings.ToUpper(strings.TrimSpace(s)))
	}
	return out
}

func notice(msg string) { fmt.Fprintln(os.Stderr, msg) }

// locationNotice says which sync directory is in use when a setting chose it,
// so that one left over from another project does not go unseen.
func locationNotice(root string, src store.Source) {
	if src.From != "" {
		notice(fmt.Sprintf("plane-sync: using %s (from %s)", root, src.From))
	}
}

// withSession finds the root, takes the lock and runs fn.
func withSession(ctx context.Context, c *cli, needsAPI, dryRun, forced bool, fn func(*syncer.Session) error) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	root, src, err := store.Locate(wd, c.Dir)
	if err != nil {
		return err
	}
	locationNotice(root, src)
	release, err := store.Lock(root, notice)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := store.LoadConfig(root)
	if err != nil {
		return err
	}
	if !item.ValidLayout(cfg.Layout) {
		return fmt.Errorf("config.yml: unknown layout %q (want %s)", cfg.Layout, strings.Join(item.Layouts, ", "))
	}
	db, err := store.OpenDB(ctx, root)
	if err != nil {
		return err
	}
	defer db.Close()
	s := &syncer.Session{Root: root, Cfg: cfg, DB: db, Dry: dryRun, Force: forced, Out: os.Stdout, Err: os.Stderr}
	if needsAPI {
		key, _, err := store.APIKey(wd, root)
		if err != nil {
			return err
		}
		s.API = plane.New(cfg.APIBase, cfg.Workspace, key)
	}
	if err := s.Load(ctx); err != nil {
		return err
	}
	if err := fn(s); err != nil {
		_ = s.Finish() // still show what was refused before the failure
		return err
	}
	return s.Finish()
}

func (c *pullCmd) Run(ctx context.Context, g *cli) error {
	return withSession(ctx, g, true, c.DryRun, c.Force, func(s *syncer.Session) error {
		return s.Run(ctx, syncer.Pull, identifiers(c.Items))
	})
}

func (c *pushCmd) Run(ctx context.Context, g *cli) error {
	return withSession(ctx, g, true, c.DryRun, c.Force, func(s *syncer.Session) error {
		return s.Run(ctx, syncer.Push, identifiers(c.Items))
	})
}

func (c *syncCmd) Run(ctx context.Context, g *cli) error {
	return withSession(ctx, g, true, c.DryRun, false, func(s *syncer.Session) error {
		return s.Run(ctx, syncer.Sync, identifiers(c.Items))
	})
}

func (c *statusCmd) Run(ctx context.Context, g *cli) error {
	// status changes nothing, so it is a dry session: no leftover cleanup.
	return withSession(ctx, g, false, true, false, func(s *syncer.Session) error {
		return s.Status(identifiers(c.Items), c.Diff)
	})
}

func (c *fixCmd) Run(ctx context.Context, g *cli) error {
	return withSession(ctx, g, false, c.DryRun, false, func(s *syncer.Session) error {
		_, err := s.FixRelationships(ctx)
		return err
	})
}

func (c *resolveCmd) Run(ctx context.Context, g *cli) error {
	return withSession(ctx, g, false, c.DryRun, false, func(s *syncer.Session) error {
		return s.Resolve(ctx, identifiers(c.Items))
	})
}

func main() {
	color.NoColor = !isatty.IsTerminal(os.Stderr.Fd()) || os.Getenv("NO_COLOR") != ""
	slog.SetDefault(slog.New(slogcolor.NewHandler(os.Stderr, &slogcolor.Options{
		Level:       slog.LevelInfo,
		TimeFormat:  "15:04:05",
		MsgColor:    color.New(),
		SrcFileMode: slogcolor.Nop,
		NoColor:     color.NoColor,
	})))

	runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var c cli
	k := kong.Parse(&c,
		kong.Name("plane-sync"),
		kong.Description("Work with a Plane project as markdown files. AI agents: run plane-sync --skill first."),
		kong.UsageOnError(),
		kong.Vars{"apibase": plane.DefaultAPIBase, "version": version},
		kong.BindTo(runCtx, (*context.Context)(nil)),
	)
	err := k.Run(&c)
	interrupted := runCtx.Err() != nil
	stop()
	switch {
	case err == nil:
	case interrupted:
		fmt.Fprintln(os.Stderr, "plane-sync: interrupted")
		os.Exit(130)
	case errors.Is(err, syncer.ErrRefused):
		os.Exit(1) // already reported
	default:
		_, _ = color.New(color.FgRed).Fprintf(os.Stderr, "plane-sync: %v\n", err)
		os.Exit(1)
	}
}
