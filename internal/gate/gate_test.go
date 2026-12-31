package gate

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGateLimitsHowManyRun(t *testing.T) {
	g := New(2, time.Minute)
	var now, most atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			leave, err := g.Enter(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			defer leave()
			n := now.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(time.Millisecond)
			now.Add(-1)
		})
	}
	wg.Wait()
	if m := most.Load(); m > 2 {
		t.Fatalf("%d at once, want at most 2", m)
	}
}

func TestGateDoesNotWaitForever(t *testing.T) {
	g := New(1, 20*time.Millisecond)
	leave, err := g.Enter(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Enter(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("waiting too long: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(1, time.Minute).Enter(ctx); err != nil {
		t.Fatalf("a free gate: %v", err)
	}
	g.wait = time.Minute
	if _, err := g.Enter(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("a caller who left: %v", err)
	}
	leave()
	if leave, err = g.Enter(context.Background()); err != nil {
		t.Fatalf("after leaving: %v", err)
	}
	leave()
}
