// Package nightly makes everyone's paper: gather every source, then write
// each reader's edition with AI. The server runs it on the schedule set in
// Settings › AI; `paper nightly` runs it once from the command line.
package nightly

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/puzzle"
	"ai-newspaper/internal/store"
)

type Job struct {
	Store   *store.Store
	Collect *collect.Runner
	Build   *edition.Builder
	Log     *slog.Logger
	// Notify, if set, is called for each reader whose paper is done.
	Notify func(ctx context.Context, userID, date string)
	// Puzzles, if set, makes the day's crosswords after the papers.
	Puzzles *puzzle.Maker
}

// Run gathers, prunes and writes. wait is how long to wait for the AI
// computer to wake before falling back.
func (j *Job) Run(ctx context.Context, wait time.Duration) error {
	start := time.Now()
	sources, err := j.Store.EnabledSources(ctx)
	if err != nil {
		return err
	}
	failed, added := 0, 0
	for _, r := range j.Collect.RunAll(ctx, sources, 4) {
		added += r.New
		if r.Err != nil {
			failed++
		}
	}
	pruned, err := j.Store.PruneItems(ctx, time.Now().AddDate(0, 0, -30))
	if err != nil {
		j.Log.Error("prune", "err", err)
	}
	j.Log.Info("collect finished", "sources", len(sources), "failed", failed, "new_items", added, "pruned", pruned)

	users, err := j.Store.ActiveUserIDs(ctx)
	if err != nil {
		return err
	}
	// With model-hub's queue each reader may wait, until it fails one of them.
	run := &edition.Run{}
	for i, u := range users {
		// Only the first reader waits for the computer to wake.
		w := wait
		if i > 0 {
			w = time.Minute
		}
		date, err := j.Build.Build(ctx, u, edition.WriteOptions{Provider: edition.Auto, Wait: w, QueueWait: wait, Run: run})
		if err != nil {
			j.Log.Error("edition failed", "user", u, "err", err)
			continue
		}
		j.Log.Info("edition made", "user", u, "date", date)
		if j.Notify != nil {
			j.Notify(ctx, u, date)
		}
	}
	// After the papers (so readers never wait for it): once a week, the
	// model rewrites each reader's "what I've learned" note.
	for _, u := range users {
		if due, err := j.Build.LearnDue(ctx, u); err != nil || !due {
			continue
		}
		if err := j.Build.Learn(ctx, u, edition.WriteOptions{Provider: edition.Auto, QueueWait: wait, Run: run}); err != nil {
			j.Log.Warn("learned note", "user", u, "err", err)
		} else {
			j.Log.Info("learned note rewritten", "user", u)
		}
	}
	// Last, so that no reader waits for them.
	if j.Puzzles != nil {
		if sc, err := j.Store.Schedule(ctx); err != nil {
			j.Log.Error("puzzles", "err", err)
		} else {
			pctx, cancel := context.WithTimeout(ctx, puzzle.TimeLimit)
			if err := j.Puzzles.Make(pctx, start.In(sc.Location())); err != nil && !errors.Is(err, puzzle.ErrOff) {
				j.Log.Error("puzzles", "err", err)
			}
			cancel()
		}
	}
	j.Build.ReleaseBigModel(ctx)
	if n, err := j.Store.PruneEmbeddings(ctx, time.Now().AddDate(0, 0, -90)); err == nil && n > 0 {
		j.Log.Info("pruned embeddings", "count", n)
	}
	j.Log.Info("nightly run finished", "took", time.Since(start).Round(time.Second))
	return nil
}

// Scheduler runs the job once a day at the scheduled time.
type Scheduler struct {
	Job     *Job
	Now     func() time.Time
	mu      sync.Mutex
	busy    bool
	started time.Time
}

// Catch-up window: a server that was down at the scheduled time still makes
// the paper if it comes back within this long, but not at lunchtime.
const lateBy = 3 * time.Hour

// Loop checks the schedule every 30 seconds until ctx ends.
func (s *Scheduler) Loop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick starts the run if it's due. It returns whether it started one.
func (s *Scheduler) Tick(ctx context.Context) bool {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	st := s.Job.Store
	sc, err := st.Schedule(ctx)
	if err != nil || !sc.Enabled {
		return false
	}
	loc, err := time.LoadLocation(sc.Timezone)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)
	at, err := time.ParseInLocation("2006-01-02 15:04", local.Format("2006-01-02")+" "+sc.Time, loc)
	if err != nil {
		return false
	}
	if s.started.IsZero() {
		s.started = now
	}
	today := local.Format("2006-01-02")
	last, err := st.LastScheduledRun(ctx)
	if err != nil || last == today || local.Before(at) || local.Sub(at) > lateBy {
		return false
	}
	// Catch up only on a server that has run on schedule before: a new
	// server (or a new schedule) waits for the next scheduled time.
	if last == "" && at.Before(s.started) {
		return false
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return false
	}
	s.busy = true
	s.mu.Unlock()
	// Record first: a crash mid-run must not start it again every 30 s.
	if err := st.SetLastScheduledRun(ctx, today); err != nil {
		s.Job.Log.Error("schedule", "err", err)
	}
	go func() {
		defer func() {
			s.mu.Lock()
			s.busy = false
			s.mu.Unlock()
		}()
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Hour)
		defer cancel()
		s.Job.Log.Info("scheduled run starting", "date", today)
		if err := s.Job.Run(rctx, time.Duration(sc.WaitMinutes)*time.Minute); err != nil {
			s.Job.Log.Error("scheduled run", "err", err)
		}
	}()
	return true
}
