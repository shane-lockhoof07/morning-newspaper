package logic

import (
	"math/bits"
	"math/rand/v2"
)

// How much a solver has to see to finish a kropki.
const (
	bySteps = 1 // the simple steps of settle
	byPairs = 2 // and digits confined to two squares, or to a line in a box
	byWhat  = 3 // and "if this were a 4, that couldn't work"
)

// kropkiLevels say how many numbers a kropki starts with, at least, and what
// it takes to solve it, Monday to Sunday.
var kropkiLevels = [8]struct{ givens, need int }{
	1: {26, bySteps}, 2: {18, bySteps}, 3: {11, bySteps}, 4: {0, bySteps}, 5: {0, byPairs}, 6: {5, byWhat}, 7: {0, byWhat},
}

// solvable says whether a grid can be finished without guessing, using the
// given steps.
func (v *solver) solvable(givens string, steps int) bool {
	g := start(givens)
	for v.settle(g) {
		if g.done() {
			return true
		}
		if steps >= byPairs && v.pairs(g) || steps >= byWhat && v.whatIf(g) {
			continue
		}
		return false
	}
	return false
}

// pairs rules out digits by pairs and by where two houses cross.
func (v *solver) pairs(g *grid) bool {
	changed := false
	drop := func(i int, m uint16) {
		if g[i]&m != 0 {
			g[i] &^= m
			changed = true
		}
	}
	for _, h := range v.houses {
		for x, a := range h {
			if bits.OnesCount16(g[a]) != 2 {
				continue
			}
			for _, b := range h[x+1:] {
				if g[a] != g[b] {
					continue
				}
				for _, i := range h {
					if i != a && i != b {
						drop(i, g[a])
					}
				}
			}
		}
	}
	for x, h := range v.houses {
		for y, other := range v.houses {
			if x == y {
				continue
			}
			in := map[int]bool{}
			for _, i := range other {
				in[i] = true
			}
			var outside, inside uint16
			for _, i := range h {
				if in[i] {
					inside |= g[i]
				} else {
					outside |= g[i]
				}
			}
			only := inside &^ outside // must be where the two cross
			if only == 0 {
				continue
			}
			here := map[int]bool{}
			for _, i := range h {
				here[i] = true
			}
			for _, i := range other {
				if !here[i] {
					drop(i, only)
				}
			}
		}
	}
	return changed
}

// whatIf rules out one digit that leads straight to a contradiction.
func (v *solver) whatIf(g *grid) bool {
	for i := range g {
		if bits.OnesCount16(g[i]) < 2 {
			continue
		}
		for m := g[i]; m != 0; m &= m - 1 {
			try := *g
			try[i] = m & -m
			if !v.settle(&try) {
				g[i] &^= m & -m
				return true
			}
		}
	}
	return false
}

// MakeKropki makes a kropki for a level, 1 (Monday) to 7 (Sunday).
func MakeKropki(rng *rand.Rand, level int) *Sudoku {
	want := kropkiLevels[level]
	for {
		s := &Sudoku{Type: Kropki, Solution: randomGrid(rng), Dots: []Dot{}}
		for i := range cells {
			for _, j := range []int{i + 1, i + side} {
				if j >= cells || j == i+1 && j%side == 0 {
					continue
				}
				a, b := s.Solution[i]-'0', s.Solution[j]-'0'
				isWhite, isBlack := white[a]&(1<<b) != 0, black[a]&(1<<b) != 0
				if isWhite && isBlack { // 1 and 2: either will do
					isBlack = rng.IntN(2) == 0
				}
				if isWhite || isBlack {
					s.Dots = append(s.Dots, Dot{A: i, B: j, Black: isBlack})
				}
			}
		}
		// Take numbers away for as long as it can still be solved.
		v, givens, left := newSolver(s), []byte(s.Solution), cells
		for _, i := range rng.Perm(cells) {
			if left <= want.givens {
				break
			}
			d := givens[i]
			givens[i] = '.'
			if v.solvable(string(givens), want.need) {
				left--
			} else {
				givens[i] = d
			}
		}
		s.Givens = string(givens)
		if want.givens > 0 && left > want.givens || want.need > bySteps && v.solvable(s.Givens, want.need-1) {
			continue // not what this day needs
		}
		return s
	}
}

// randomGrid is a finished classic sudoku.
func randomGrid(rng *rand.Rand) string {
	v := newSolver(&Sudoku{Type: Classic})
	var fill func(g grid) string
	fill = func(g grid) string {
		if !v.settle(&g) {
			return ""
		}
		if g.done() {
			return g.String()
		}
		at, least := -1, side+1
		for _, i := range rng.Perm(cells) {
			if n := bits.OnesCount16(g[i]); n > 1 && n < least {
				at, least = i, n
			}
		}
		for _, d := range rng.Perm(side) {
			if g[at]&(1<<(d+1)) != 0 {
				next := g
				next[at] = 1 << (d + 1)
				if out := fill(next); out != "" {
					return out
				}
			}
		}
		return ""
	}
	var empty grid
	for i := range empty {
		empty[i] = anyDigit
	}
	return fill(empty)
}
