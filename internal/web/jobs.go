package web

import (
	"context"
	"sync"
	"time"
)

// jobs runs at most one background AI job per reader. The page shows the
// progress from the sections' own status, so the job keeps no state beyond
// "running".
type jobs struct {
	mu      sync.Mutex
	running map[string]bool
	wg      sync.WaitGroup
}

// start runs fn in the background for userID unless a job of theirs is
// already running. It reports whether fn was started.
func (j *jobs) start(userID string, timeout time.Duration, fn func(ctx context.Context)) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.running == nil {
		j.running = map[string]bool{}
	}
	if j.running[userID] {
		return false
	}
	j.running[userID] = true
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		defer func() {
			j.mu.Lock()
			delete(j.running, userID)
			j.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		fn(ctx)
	}()
	return true
}

func (j *jobs) busy(userID string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.running[userID]
}

// Wait blocks until running jobs finish (tests, shutdown).
func (j *jobs) Wait() { j.wg.Wait() }
