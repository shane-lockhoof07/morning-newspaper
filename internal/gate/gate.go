// Package gate limits how many pieces of memory-hungry work run at once. The
// rest wait in line, for a limited time.
package gate

import (
	"context"
	"errors"
	"time"
)

// ErrBusy means the wait was too long, or the caller gave up.
var ErrBusy = errors.New("too busy")

// Gate lets a few through at a time.
type Gate struct {
	slots chan struct{}
	wait  time.Duration
}

// New lets n through at a time; the others wait at most wait.
func New(n int, wait time.Duration) *Gate {
	return &Gate{slots: make(chan struct{}, n), wait: wait}
}

// Enter waits for a turn, in order of arrival. Call leave when done. The
// error is always ErrBusy.
func (g *Gate) Enter(ctx context.Context) (leave func(), err error) {
	leave = func() { <-g.slots }
	select {
	case g.slots <- struct{}{}:
		return leave, nil
	default:
	}
	t := time.NewTimer(g.wait)
	defer t.Stop()
	select {
	case g.slots <- struct{}{}:
		return leave, nil
	case <-t.C:
	case <-ctx.Done():
	}
	return nil, ErrBusy
}
