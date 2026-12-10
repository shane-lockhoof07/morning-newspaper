package nightly

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/store"
)

func TestSchedulerRunsOnceADayAtTheTime(t *testing.T) {
	conn, _ := db.Open(filepath.Join(t.TempDir(), "t.db"))
	defer conn.Close()
	db.Migrate(context.Background(), conn)
	keys, _ := crypto.Parse("")
	st := &store.Store{DB: conn, Keys: keys}
	ctx := context.Background()
	if err := st.SaveSchedule(ctx, store.Schedule{Enabled: true, Time: "05:00", Timezone: "America/Denver", WaitMinutes: 0}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	job := &Job{Store: st, Collect: &collect.Runner{Store: st, Log: log}, Build: &edition.Builder{Store: st, Log: log}, Log: log}
	den, _ := time.LoadLocation("America/Denver")
	clock := time.Date(2026, 12, 9, 5, 30, 0, 0, den) // starts after today's time, never run before
	s := &Scheduler{Job: job, Now: func() time.Time { return clock }}
	if s.Tick(ctx) {
		t.Fatal("a new server caught up on a run it never had")
	}
	clock = time.Date(2026, 12, 9, 23, 0, 0, 0, den)
	if s.Tick(ctx) {
		t.Fatal("ran in the evening")
	}
	clock = time.Date(2026, 12, 10, 4, 59, 0, 0, den)
	if s.Tick(ctx) {
		t.Fatal("ran early")
	}
	clock = time.Date(2026, 12, 10, 5, 0, 10, 0, den)
	if !s.Tick(ctx) {
		t.Fatal("didn't run at the time")
	}
	waitIdle(s)
	if s.Tick(ctx) {
		t.Fatal("ran twice in a day")
	}
	// Down at 05:00 the next day, back at 06:30: catches up.
	clock = time.Date(2026, 12, 11, 6, 30, 0, 0, den)
	if !s.Tick(ctx) {
		t.Fatal("didn't catch up")
	}
	waitIdle(s)
	// Back at noon: too late, skip the day.
	clock = time.Date(2026, 12, 12, 12, 0, 0, 0, den)
	if s.Tick(ctx) {
		t.Fatal("ran at noon")
	}
}

func waitIdle(s *Scheduler) {
	for range 200 {
		s.mu.Lock()
		b := s.busy
		s.mu.Unlock()
		if !b {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
