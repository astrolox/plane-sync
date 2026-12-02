package syncer

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/astrolox/plane-sync/internal/plane"
)

// now is the clock the progress reports use; tests replace it.
var now = time.Now

const (
	progressEvery = 10 * time.Second // at most one progress line this often
	paceSample    = 10               // items done before the measured pace is used
	nameRequests  = 4                // states, labels, modules, members
)

// work is what one item is expected to cost. Both are false for an item that
// needs no calls to Plane.
type work struct{ fetch, push bool }

// expect predicts what one() will do with an item. It is only used to
// estimate the run, so it ignores what earlier items in the run change.
func (r *run) expect(id string) work {
	row, f := r.rows[id], r.local.byID[id]
	st, onServer := r.remote.stamps[id]
	if (f != nil && f.err != nil) || r.refused[id] {
		return work{}
	}
	if row == nil {
		switch {
		case !onServer:
			return work{push: f != nil && r.mode.Push}
		default:
			return work{fetch: f != nil || r.mode.Pull}
		}
	}
	if !onServer {
		return work{}
	}
	deleted := f == nil
	changed := deleted || hashOf(f.data) != row.LocalHash
	remote := changedOnPlane(row, st.Stamp())
	switch {
	case deleted:
		return work{fetch: r.mode.Pull && remote}
	case r.Force && !r.mode.Push && (changed || r.explicit):
		return work{fetch: true}
	case remote:
		return work{fetch: r.mode.Pull || changed}
	}
	return work{push: changed && r.mode.Push}
}

// progress reports how far a run is through the items that need calls to
// Plane, and roughly how long the rest will take.
type progress struct {
	total, done    int
	requests       int // expected for the items not yet started
	perFetch       int // requests to fetch one item
	started, since time.Time
	printed        time.Time
}

// begin counts the work, announces it with an estimate, and reads what every
// fetch shares, so that the pace measured later is that of items alone. It
// returns nil, having made no calls, when no item needs any.
func (r *run) begin(ctx context.Context, newFiles int, ids []string) (*progress, map[string]work, error) {
	expected := map[string]work{}
	fetches, pushes := 0, newFiles
	for _, id := range ids {
		w := r.expect(id)
		switch {
		case w.fetch:
			fetches++
		case w.push:
			pushes++
		default:
			continue
		}
		expected[id] = w
	}
	if fetches+pushes == 0 {
		return nil, expected, nil
	}

	p := &progress{total: fetches + pushes, perFetch: 2, started: now()} // comments, relations
	bulk := r.mode.Pull && !r.explicit
	if !bulk {
		p.perFetch++ // the item itself
	}
	slog.Info("counted the work; reading project settings", "on_plane", len(r.remote.stamps),
		"local_files", len(r.local.byID)+len(r.local.noID), "to_fetch", fetches, "to_push", pushes)
	n, err := r.loadNames(ctx)
	if err != nil {
		return nil, nil, err
	}
	// A push is counted as one write, though it may need several.
	p.requests = fetches * p.perFetch
	if !r.Dry {
		p.requests += pushes
	}
	setup := 0
	if fetches > 0 {
		setup = len(n.moduleIDs)
		if bulk {
			setup++
		}
	}
	total := 1 + nameRequests + setup + p.requests
	slog.Info("estimated time", "requests", fmt.Sprintf("about %d", total),
		"total", approx(rateLimitTime(total))+"; longer if Plane is slow")

	if fetches > 0 {
		if bulk {
			slog.Info("reading the full item list")
			if err := r.loadBulk(ctx); err != nil {
				return nil, nil, err
			}
		}
		if _, err := r.moduleMembership(ctx); err != nil {
			return nil, nil, err
		}
	}
	p.since = now()
	return p, expected, nil
}

// next is called before each item that needs calls to Plane.
func (p *progress) next(id string, w work) {
	t := now()
	if p.done == 0 || t.Sub(p.printed) >= progressEvery {
		p.printed = t
		slog.Info("progress", "item", id, "n", p.done+1, "of", p.total,
			"elapsed", t.Sub(p.started).Round(time.Second), "remaining", approx(p.remaining(t)))
	}
	p.done++
	if w.fetch {
		p.requests -= p.perFetch
	} else if p.requests > 0 {
		p.requests--
	}
}

// remaining estimates the time for the items from here on: what the rate
// limit allows at best, or longer if the items so far have been slower.
func (p *progress) remaining(now time.Time) time.Duration {
	d := rateLimitTime(p.requests)
	if p.done >= paceSample {
		pace := now.Sub(p.since) / time.Duration(p.done)
		d = max(d, pace*time.Duration(p.total-p.done))
	}
	return d
}

func (p *progress) finish() {
	slog.Info("finished", "items", p.total, "elapsed", now().Sub(p.started).Round(time.Second))
}

func rateLimitTime(requests int) time.Duration {
	return time.Duration(requests) * time.Minute / plane.RequestsPerMinute
}

// approx words an estimate, rounded up to the next full minute.
func approx(d time.Duration) string {
	minutes := max(1, (d+time.Minute-1)/time.Minute)
	return fmt.Sprintf("about %dm (approximate)", minutes)
}
