// Package collect fetches items from a user's sources: news feeds, weather,
// calendar, mail and the user's own apps.
package collect

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"ai-newspaper/internal/store"
)

// Collector fetches the current items of one source.
type Collector interface {
	Collect(ctx context.Context, src store.Source) ([]store.Item, error)
}

// errUnavailable marks a source type the app can't read yet.
type errUnavailable string

func (e errUnavailable) Error() string { return string(e) }

type unavailable string

func (u unavailable) Collect(context.Context, store.Source) ([]store.Item, error) {
	return nil, errUnavailable(u)
}

// Runner runs collectors and records their outcome on the source.
type Runner struct {
	Store      *store.Store
	Log        *slog.Logger
	Collectors map[string]Collector
	Timeout    time.Duration // per source
	// Reader reads the full stories after a RunAll; nil skips that (demo).
	Reader *Reader
}

// NewRunner wires the real collectors; demo replaces them with canned data
// so nothing leaves the machine.
func NewRunner(st *store.Store, log *slog.Logger, demo bool) *Runner {
	client := NewClient(30 * time.Second)
	cs := map[string]Collector{
		"weather":         &Weather{Client: client},
		"rss":             &RSS{Client: client},
		"search":          &Search{Client: client},
		"workout":         &Workout{Store: st, Client: client},
		"google_calendar": &Google{Store: st, Client: client},
		"gmail":           &Google{Store: st, Client: client},
	}
	if demo {
		for k := range cs {
			cs[k] = Demo{}
		}
		return &Runner{Store: st, Log: log, Collectors: cs, Timeout: 45 * time.Second}
	}
	return &Runner{Store: st, Log: log, Collectors: cs, Timeout: 45 * time.Second, Reader: NewReader(client, log)}
}

// Result is the outcome of one source.
type Result struct {
	Source store.Source
	Found  int
	New    int
	Err    error  // raw, for the log
	Reason string // plain language, shown to the user
}

// RunOne collects one source and records the outcome on it.
func (r *Runner) RunOne(ctx context.Context, src store.Source) Result {
	res := Result{Source: src}
	c, ok := r.Collectors[src.Kind]
	if !ok {
		c = unavailable("This kind of source isn't supported.")
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	items, err := c.Collect(ctx, r.withReach(ctx, src))
	if err == nil {
		res.Found = len(items)
		res.New, err = r.Store.SaveItems(ctx, src.ID, items)
		if err != nil {
			r.Log.Error("save items", "source", src.ID, "err", err)
			res.Err, res.Reason = err, "Couldn't save what was found. It has been logged."
		}
	} else {
		var u errUnavailable
		res.Err = err
		if errors.As(err, &u) {
			res.Reason = string(u)
		} else {
			res.Reason = Explain(err)
		}
	}
	// Mark with a fresh context: a timeout on the fetch must still be recorded.
	mctx, mcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer mcancel()
	if err := r.Store.MarkSourceRun(mctx, src.ID, res.Reason); err != nil {
		r.Log.Error("mark source run", "source", src.ID, "err", err)
	}
	level := slog.LevelInfo
	if res.Err != nil {
		level = slog.LevelWarn
	}
	r.Log.Log(ctx, level, "collected", "source", src.ID, "kind", src.Kind, "found", res.Found, "new", res.New, "err", res.Err)
	return res
}

// withReach gives a news source how far back it looks, which a feed or site
// takes from the interest whose section it prints in.
func (r *Runner) withReach(ctx context.Context, src store.Source) store.Source {
	if src.Kind != "rss" && src.Kind != "search" {
		return src
	}
	v, err := r.Store.ReachOf(ctx, src.ID)
	if err != nil || v == src.Config["reach"] {
		return src
	}
	cfg := make(map[string]string, len(src.Config)+1)
	for k, x := range src.Config {
		cfg[k] = x
	}
	cfg["reach"] = v
	src.Config = cfg
	return src
}

// RunAll collects every source, a few at a time.
func (r *Runner) RunAll(ctx context.Context, sources []store.Source, parallel int) []Result {
	if parallel < 1 {
		parallel = 1
	}
	out := make([]Result, len(sources))
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = r.RunOne(ctx, src)
		}()
	}
	wg.Wait()
	if r.Reader != nil {
		var news []int64
		for _, res := range out {
			if res.Err == nil && (res.Source.Kind == "rss" || res.Source.Kind == "search") {
				news = append(news, res.Source.ID)
			}
		}
		r.Reader.Run(ctx, r.Store, news)
	}
	return out
}
