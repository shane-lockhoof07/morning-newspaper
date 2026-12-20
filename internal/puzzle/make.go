package puzzle

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/store"
)

// The stock of filled grids, by kind and tier (cmd/makegrids).
//
//go:embed grids/mini-*.txt grids/daily-*.txt
var stock embed.FS

// Stock lists the grids for a kind of puzzle at a level.
func Stock(kind string, level Level) ([]string, error) {
	b, err := stock.ReadFile("grids/" + kind + "-" + level.tier() + ".txt")
	return strings.Fields(string(b)), err
}

// gridTries is how many grids to try before going without a puzzle: a clue
// that fails its checks is never printed. A daily takes many minutes.
var gridTries = map[string]int{Mini: 5, Daily: 3}

// TimeLimit is how long making a day's puzzles may take.
const TimeLimit = 2 * time.Hour

// ErrOff means the puzzles aren't turned on, or no model is set up for them.
var ErrOff = errors.New("puzzles are off")

// Maker makes the day's puzzles.
type Maker struct {
	Store *store.Store
	Hub   *modelhub.Hub // calls go through its queue; nil: straight to Ollama
	Log   *slog.Logger
	// Model replaces the model from the settings (tests, samples).
	Model func(kind, ref string) ai.Model
}

// Make makes the mini and the daily for a date, those it doesn't have yet. One
// failing doesn't stop the other.
func (m *Maker) Make(ctx context.Context, date time.Time) error {
	set, err := m.Store.PuzzleSettings(ctx)
	if err != nil {
		return err
	}
	if !set.Enabled {
		return ErrOff
	}
	model, release, err := m.model(ctx, set)
	if err != nil {
		return err
	}
	defer release()
	var errs []error
	for _, kind := range []string{Mini, Daily} {
		if err := m.make(ctx, model, date, kind); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", kind, err))
			if errors.Is(err, ai.ErrUnavailable) || ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

func (m *Maker) model(ctx context.Context, set store.PuzzleSettings) (func(kind, ref string) ai.Model, func(), error) {
	if m.Model != nil {
		return m.Model, func() {}, nil
	}
	a, err := m.Store.AISettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	name := set.Model
	if name == "" {
		name = a.LocalModel
	}
	if name == "" {
		return nil, nil, ErrOff
	}
	if m.Hub != nil {
		return func(kind, ref string) ai.Model {
			return &ai.Queued{Hub: m.Hub, Model: name, Kind: kind, Ref: ref}
		}, func() {}, nil
	}
	if a.LocalURL == "" {
		return nil, nil, ErrOff
	}
	o := ai.NewOllama(a.LocalURL, name)
	return func(string, string) ai.Model { return o }, func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if _, err := o.Release(rctx, 7<<30); err != nil {
			m.Log.Warn("puzzle: release model", "err", err)
		}
	}, nil
}

func (m *Maker) make(ctx context.Context, model func(kind, ref string) ai.Model, date time.Time, kind string) error {
	day := date.Format("2006-01-02")
	if has, err := m.Store.HasPuzzle(ctx, day, kind); err != nil || has {
		return err
	}
	level := LevelFor(date.Weekday())
	grids, err := m.fresh(ctx, kind, level)
	if err != nil {
		return err
	}
	w := &Writer{Model: model, Log: m.Log}
	for try, line := range grids[:min(len(grids), gridTries[kind])] {
		g, err := ParseGrid(line)
		if err != nil {
			return err
		}
		start := time.Now()
		p, err := w.Write(ctx, g, level, "puzzle:"+day+":"+kind)
		if err != nil {
			return err
		}
		var bad []string
		for _, c := range p.Clues {
			if c.Problem != "" {
				bad = append(bad, fmt.Sprintf("%s: %q: %s", c.Answer, c.Text, c.Problem))
			}
		}
		m.Log.Info("puzzle written", "date", day, "kind", kind, "level", int(level), "try", try+1,
			"took", time.Since(start).Round(time.Second), "clues", len(p.Clues), "failed", bad)
		if len(bad) > 0 {
			continue
		}
		out := store.Puzzle{Date: day, Kind: kind, Level: int(level), Cells: g.Cells, Model: model("clue", "").Name()}
		for _, c := range p.Clues {
			out.Clues = append(out.Clues, c.Text)
		}
		return m.Store.SavePuzzle(ctx, out)
	}
	return errors.New("no grid got a full set of good clues")
}

// fresh lists the stock in random order, without the grids printed before
// (unless that's all of them).
func (m *Maker) fresh(ctx context.Context, kind string, level Level) ([]string, error) {
	all, err := Stock(kind, level)
	if err != nil {
		return nil, err
	}
	used, err := m.Store.UsedGrids(ctx, kind)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range all {
		if !used[g] {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		out = all
	}
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out, nil
}
