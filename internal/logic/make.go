package logic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"ai-newspaper/internal/store"
)

// The day's places for logic puzzles, which are also in their addresses: four
// that are always there, and three sizes of the day's own kind. A kind that
// can't be done on paper brings another along for it, in the Paper slots,
// which only the printed page and the e-reader show.
const (
	SudokuSlot = "sudoku"
	Easy       = "easy"
	Medium     = "medium"
	Hard       = "hard"
	paper      = "paper-"
)

var sizes = []struct {
	slot  string
	level int
}{{Easy, 1}, {Medium, 3}, {Hard, 5}}

// Slots are all there can be, in the order they're shown.
var Slots = []string{SudokuSlot, Rectangles, Towers, Tracks, Easy, Medium, Hard, paper + Easy, paper + Medium, paper + Hard}

// IsSlot says whether an address names a logic puzzle.
func IsSlot(s string) bool { return slices.Contains(Slots, s) }

// PaperOnly says whether a slot is only for paper and the e-reader.
func PaperOnly(slot string) bool { return strings.HasPrefix(slot, paper) }

// Rotating says whether a slot is one of the day's three sizes.
func Rotating(slot string) bool {
	slot = strings.TrimPrefix(slot, paper)
	return slot == Easy || slot == Medium || slot == Hard
}

// week is the kind of puzzle of each day, from Sunday as time.Weekday has it.
var week = [7]string{Galaxies, LightUp, Tents, Pattern, Map, Bridges, Untangle}

// TathamLink is the home of the collection that made most of the stock.
const TathamLink = "https://www.chiark.greenend.org.uk/~sgtatham/puzzles/"

const tathamCredit = "Simon Tatham's Portable Puzzle Collection"

// LevelFor is a day's level, harder every day: 1 on Monday to 7 on Sunday.
func LevelFor(d time.Weekday) int { return (int(d)+6)%7 + 1 }

func dayNumber(date time.Time) int {
	y, m, d := date.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / (24 * 60 * 60))
}

// SudokuFor is the kind of sudoku a date gets. They take turns, and as there
// are four for the week's seven days, each comes at every level in its turn.
func SudokuFor(date time.Time) string { return Types[dayNumber(date)%len(Types)] }

// planned is what a date gets in a slot.
type planned struct {
	slot, kind string
	level      int
}

func plan(date time.Time) []planned {
	level := LevelFor(date.Weekday())
	out := []planned{{SudokuSlot, SudokuFor(date), level}, {Rectangles, Rectangles, level}, {Towers, Towers, level}, {Tracks, Tracks, level}}
	kind := week[date.Weekday()]
	for _, s := range sizes {
		out = append(out, planned{s.slot, kind, s.level})
	}
	if kind == Untangle { // dragging dots about doesn't work on paper
		other := []string{LightUp, Tents}[dayNumber(date)/7%2]
		for _, s := range sizes {
			out = append(out, planned{paper + s.slot, other, s.level})
		}
	}
	return out
}

// Missing counts the slots of a date that have no puzzle yet.
func Missing(ctx context.Context, st *store.Store, date time.Time) (int, error) {
	n := 0
	for _, p := range plan(date) {
		has, err := st.HasLogic(ctx, date.Format("2006-01-02"), p.slot)
		if err != nil {
			return 0, err
		}
		if !has {
			n++
		}
	}
	return n, nil
}

// Make puts a date's logic puzzles in the paper, those it doesn't have yet.
// One failing doesn't stop the others. The household's own sudoku, if any, go
// before the shipped ones.
func Make(ctx context.Context, st *store.Store, date time.Time, own []Own) error {
	return makeWith(ctx, st, date, own, rand.IntN)
}

// MakeSame is Make for the demo: a date always gets the same puzzles.
func MakeSame(ctx context.Context, st *store.Store, date time.Time) error {
	return makeWith(ctx, st, date, nil, func(int) int { return 0 })
}

func makeWith(ctx context.Context, st *store.Store, date time.Time, own []Own, choose func(int) int) error {
	day := date.Format("2006-01-02")
	var errs []error
	for _, p := range plan(date) {
		has, err := st.HasLogic(ctx, day, p.slot)
		if err == nil && !has {
			var out store.LogicPuzzle
			if out, err = pick(ctx, st, p, own, choose); err == nil {
				out.Date = day
				err = st.SaveLogic(ctx, out)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.slot, err))
		}
	}
	return errors.Join(errs...)
}

// pick chooses a puzzle that hasn't been printed yet, unless all have.
func pick(ctx context.Context, st *store.Store, p planned, own []Own, choose func(int) int) (store.LogicPuzzle, error) {
	out := store.LogicPuzzle{Slot: p.slot, Type: p.kind, Level: p.level}
	used, err := st.UsedLogic(ctx, p.kind)
	if err != nil {
		return out, err
	}
	var mine []Own
	for _, o := range own {
		if o.Type == p.kind && o.Level == p.level && !used[o.Solution] {
			mine = append(mine, o)
		}
	}
	if len(mine) > 0 {
		o := mine[choose(len(mine))]
		b, err := json.Marshal(o.Sudoku)
		out.Puzzle, out.Solution, out.Credit, out.Link = string(b), o.Solution, o.Credit, o.Link
		return out, err
	}
	type candidate struct {
		solution string
		puzzle   any
	}
	var all, fresh []candidate
	add := func(level int, c candidate) {
		if level != p.level {
			return
		}
		all = append(all, c)
		if !used[c.solution] {
			fresh = append(fresh, c)
		}
	}
	if slices.Contains(Types, p.kind) {
		list, err := Stock(p.kind)
		if err != nil {
			return out, err
		}
		for _, s := range list {
			add(s.Level, candidate{s.Solution, s.Sudoku})
		}
	} else {
		list, err := Games(p.kind)
		if err != nil {
			return out, err
		}
		for _, g := range list {
			add(g.Level, candidate{g.Solution, GameRow{g.Game}})
		}
	}
	if len(fresh) == 0 {
		fresh = all
	}
	if len(fresh) == 0 {
		return out, fmt.Errorf("no %s in stock at level %d", p.kind, p.level)
	}
	c := fresh[choose(len(fresh))]
	b, err := json.Marshal(c.puzzle)
	if err != nil {
		return out, err
	}
	out.Puzzle, out.Solution = string(b), c.solution
	if p.kind != Kropki { // the paper's own
		out.Credit, out.Link = tathamCredit, TathamLink
	}
	return out, nil
}

// GameRow is how a puzzle other than a sudoku is stored.
type GameRow struct {
	Game string `json:"game"`
}
