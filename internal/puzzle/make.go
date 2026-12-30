package puzzle

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/logic"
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

// GridTries is how many grids the night tries for a kind of puzzle.
func GridTries(kind string) int { return gridTries[kind] }

// TimeLimit is how long making a day's puzzles may take.
const TimeLimit = 2 * time.Hour

// ErrOff means the puzzles aren't turned on, or no model is set up for the
// puzzles the AI makes.
var ErrOff = errors.New("puzzles are off")

// Maker makes the day's puzzles: it fetches them from Crosshare, or has the AI
// make them, as the settings say.
type Maker struct {
	Store     *store.Store
	Crosshare *Crosshare    // nil: the AI makes every puzzle
	Hub       *modelhub.Hub // the AI's calls go through its queue; nil: straight to Ollama
	Log       *slog.Logger
	Sudoku    []logic.Own // the household's own, used before the shipped ones
	// Model replaces the model from the settings (tests, samples).
	Model func(kind, ref string) ai.Model
	// RepairTime is how long one try at swapping words may take (10 s if 0).
	RepairTime time.Duration

	ollama *ai.Ollama // to release after a night's run
}

// Make makes a date's logic puzzles and crosswords, those it doesn't have yet. One
// failing doesn't stop the other.
func (m *Maker) Make(ctx context.Context, date time.Time) error {
	set, err := m.Store.PuzzleSettings(ctx)
	if err != nil {
		return err
	}
	if !set.Enabled {
		return ErrOff
	}
	// The logic puzzles first: they're only picked from the stock.
	return errors.Join(logic.Make(ctx, m.Store, date, m.Sudoku), m.crosswords(ctx, set, date))
}

// crosswords makes the mini and the daily, those the date doesn't have yet.
func (m *Maker) crosswords(ctx context.Context, set store.PuzzleSettings, date time.Time) error {
	from := set.From()
	if m.Crosshare == nil && from == "crosshare-only" {
		return errors.New("puzzles: no way to reach Crosshare")
	}
	// The model is set up only if a puzzle needs it.
	var model func(kind, ref string) ai.Model
	var modelErr error
	defer func() {
		if model != nil {
			m.release()
		}
	}()
	day := date.Format("2006-01-02")
	level := LevelFor(date.Weekday())
	var errs []error
	for _, kind := range []string{Mini, Daily} {
		if has, err := m.Store.HasPuzzle(ctx, day, kind); err != nil || has {
			if err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if from != "ai" && m.Crosshare != nil {
			err := m.fetch(ctx, day, kind, level)
			if err == nil {
				continue
			}
			m.Log.Warn("puzzle: nothing from Crosshare", "kind", kind, "level", int(level), "err", err)
			if from == "crosshare-only" || ctx.Err() != nil {
				errs = append(errs, fmt.Errorf("%s: %w", kind, err))
				continue
			}
		}
		if model == nil && modelErr == nil {
			model, modelErr = m.model(ctx, set)
		}
		if modelErr != nil {
			if from == "ai" && errors.Is(modelErr, ErrOff) {
				return ErrOff
			}
			errs = append(errs, fmt.Errorf("%s: %w", kind, modelErr))
			continue
		}
		if err := m.make(ctx, model, day, kind, level); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", kind, err))
			if errors.Is(err, ai.ErrUnavailable) || ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}

// fetch saves a puzzle from Crosshare.
func (m *Maker) fetch(ctx context.Context, day, kind string, level Level) error {
	used, err := m.Store.UsedSources(ctx)
	if err != nil {
		return err
	}
	f, err := m.Crosshare.Find(ctx, kind, level, used)
	if err != nil {
		return err
	}
	m.Log.Info("puzzle fetched", "date", day, "kind", kind, "level", int(level), "crosshare", f.ID, "title", f.Title)
	return m.Store.SavePuzzle(ctx, store.Puzzle{Date: day, Kind: kind, Level: int(level), Cells: f.Grid.Cells,
		Clues: f.Clues, Source: f.ID, Title: f.Title, Author: f.Author})
}

func (m *Maker) model(ctx context.Context, set store.PuzzleSettings) (func(kind, ref string) ai.Model, error) {
	if m.Model != nil {
		return m.Model, nil
	}
	a, err := m.Store.AISettings(ctx)
	if err != nil {
		return nil, err
	}
	name := set.Model
	if name == "" {
		name = a.LocalModel
	}
	if name == "" {
		return nil, ErrOff
	}
	if m.Hub != nil {
		return func(kind, ref string) ai.Model {
			return &ai.Queued{Hub: m.Hub, Model: name, Kind: kind, Ref: ref}
		}, nil
	}
	if a.LocalURL == "" {
		return nil, ErrOff
	}
	o := ai.NewOllama(a.LocalURL, name)
	m.ollama = o
	return func(string, string) ai.Model { return o }, nil
}

// release lets Ollama unload the model, when the calls went straight to it.
func (m *Maker) release() {
	if m.ollama == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := m.ollama.Release(ctx, 7<<30); err != nil {
		m.Log.Warn("puzzle: release model", "err", err)
	}
	m.ollama = nil
}

func (m *Maker) make(ctx context.Context, model func(kind, ref string) ai.Model, day, kind string, level Level) error {
	grids, err := m.fresh(ctx, kind, level)
	if err != nil {
		return err
	}
	p, err := m.Build(ctx, model, grids[:min(len(grids), gridTries[kind])], level, "puzzle:"+day+":"+kind)
	if err != nil {
		return err
	}
	return m.save(ctx, p, day, kind, level, model("clue", "").Name())
}

// Build makes a puzzle from the first of the grids whose clues all pass,
// swapping words that no clue works for.
func (m *Maker) Build(ctx context.Context, model func(kind, ref string) ai.Model, grids []string, level Level, ref string) (Puzzle, error) {
	w := &Writer{Model: model, Log: m.Log}
	for try, line := range grids {
		g, err := ParseGrid(line)
		if err != nil {
			return Puzzle{}, err
		}
		kind := Daily
		if g.Size == Size(Mini) {
			kind = Mini
		}
		start, p, avoid := time.Now(), Rebuild(Puzzle{}, g), map[string]bool{}
		for repair := 0; ; repair++ {
			if err := w.Finish(ctx, &p, level, ref); err != nil {
				return p, err
			}
			var bad, failed []string
			for _, c := range p.Clues {
				if c.Problem != "" {
					bad, avoid[c.Answer] = append(bad, c.Answer), true
					failed = append(failed, fmt.Sprintf("%s: %q: %s", c.Answer, c.Text, c.Problem))
				}
			}
			m.Log.Info("puzzle written", "ref", ref, "level", int(level), "grid", try+1, "repair", repair,
				"took", time.Since(start).Round(time.Second), "clues", len(p.Clues), "failed", failed)
			if len(bad) == 0 {
				return p, nil
			}
			if repair == maxRepairs {
				break
			}
			// Swap the words that no clue works for, and words around them.
			fixed, ok := m.repair(p.Grid, bad, kind, level, avoid)
			if !ok {
				m.Log.Info("puzzle: no repair", "ref", ref, "words", bad)
				break
			}
			p = Rebuild(p, fixed)
		}
	}
	return Puzzle{}, errors.New("no grid got a full set of good clues")
}

// maxRepairs is how many times a grid's failing words are swapped.
const maxRepairs = 3

func (m *Maker) repair(g Grid, bad []string, kind string, level Level, avoid map[string]bool) (Grid, bool) {
	all, err := ShippedWords()
	if err != nil {
		m.Log.Error("puzzle: vocabulary", "err", err)
		return g, false
	}
	r, _ := RulesFor(kind, level.tier())
	f := &Filler{Words: NewWords(all, r), Avoid: func(w string) bool { return avoid[w] }, Limit: cmp.Or(m.RepairTime, 10*time.Second)}
	return Repair(g, bad, f)
}

func (m *Maker) save(ctx context.Context, p Puzzle, day, kind string, level Level, model string) error {
	out := store.Puzzle{Date: day, Kind: kind, Level: int(level), Cells: p.Grid.Cells, Model: model}
	for _, c := range p.Clues {
		out.Clues = append(out.Clues, c.Text)
	}
	return m.Store.SavePuzzle(ctx, out)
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
