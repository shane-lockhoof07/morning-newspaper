package logic

import (
	"errors"
	"math/bits"
)

// grid is what each square can still be: bit d is set if it can be d.
type grid [cells]uint16

const anyDigit = 0b1111111110

// solver knows a puzzle's rules in the form the search wants them.
type solver struct {
	houses  [][]int      // sets of nine squares that hold 1 to 9
	peers   [cells][]int // squares that must differ from this one
	cages   []Cage
	links   [cells][]link // a kropki's neighbours
	visited int
}

// link is a neighbour, and for each digit here what it can be there.
type link struct {
	to int
	ok *[side + 1]uint16
}

// The digits a neighbour can be: across a white dot, a black one, or none.
var white, black, none = dotTables()

func dotTables() (w, b, n [side + 1]uint16) {
	for x := 1; x <= side; x++ {
		for y := 1; y <= side; y++ {
			if x == y {
				continue
			}
			next, double := x-y == 1 || y-x == 1, x == 2*y || y == 2*x
			if next {
				w[x] |= 1 << y
			}
			if double {
				b[x] |= 1 << y
			}
			if !next && !double {
				n[x] |= 1 << y
			}
		}
	}
	return
}

func newSolver(s *Sudoku) *solver {
	v := &solver{cages: s.Cages}
	v.houses = make([][]int, 3*side)
	for i := range cells {
		for _, h := range []int{i / side, side + i%side, 2*side + s.Region(i)} {
			v.houses[h] = append(v.houses[h], i)
		}
	}
	groups := v.houses
	for _, c := range s.Cages {
		groups = append(groups[:len(groups):len(groups)], c.Cells)
	}
	var seen [cells][cells]bool
	for _, g := range groups {
		for _, a := range g {
			for _, b := range g {
				if a != b && !seen[a][b] {
					seen[a][b] = true
					v.peers[a] = append(v.peers[a], b)
				}
			}
		}
	}
	if s.Type == Kropki {
		dots := map[[2]int]*[side + 1]uint16{}
		for _, d := range s.Dots {
			dots[[2]int{d.A, d.B}] = &white
			if d.Black {
				dots[[2]int{d.A, d.B}] = &black
			}
		}
		join := func(a, b int) {
			t := dots[[2]int{a, b}]
			if t == nil {
				t = &none // every dot is shown, so no dot says something too
			}
			v.links[a] = append(v.links[a], link{b, t})
			v.links[b] = append(v.links[b], link{a, t})
		}
		for i := range cells {
			if i%side < side-1 {
				join(i, i+1)
			}
			if i < cells-side {
				join(i, i+side)
			}
		}
	}
	return v
}

func start(givens string) *grid {
	var g grid
	for i := range g {
		g[i] = anyDigit
		if givens[i] != '.' {
			g[i] = 1 << (givens[i] - '0')
		}
	}
	return &g
}

// settle rules out digits by simple steps until none helps: a digit already
// in the row, column, region or cage; a digit with one place left; sums and
// dots that can't work. It returns false if the grid can't be finished.
func (v *solver) settle(g *grid) bool {
	for changed := true; changed; {
		changed = false
		for i := range g {
			if g[i] == 0 {
				return false
			}
			if bits.OnesCount16(g[i]) == 1 {
				for _, p := range v.peers[i] {
					if g[p]&g[i] != 0 {
						g[p] &^= g[i]
						changed = true
					}
				}
			}
			for _, l := range v.links[i] {
				var can uint16
				for m := g[i]; m != 0; m &= m - 1 {
					can |= l.ok[bits.TrailingZeros16(m)]
				}
				if g[l.to]&^can != 0 {
					g[l.to] &= can
					changed = true
				}
			}
		}
		for _, h := range v.houses {
			var once, twice uint16
			for _, i := range h {
				twice |= once & g[i]
				once |= g[i]
			}
			if once != anyDigit {
				return false
			}
			once &^= twice
			for _, i := range h {
				if m := g[i] & once; m != 0 && m != g[i] {
					if bits.OnesCount16(m) > 1 {
						return false
					}
					g[i] = m
					changed = true
				}
			}
		}
		for _, c := range v.cages {
			var can uint16
			for _, set := range setsOf[len(c.Cells)][c.Sum] {
				fits := true
				for _, i := range c.Cells {
					fits = fits && g[i]&set != 0
				}
				if fits {
					can |= set
				}
			}
			for _, i := range c.Cells {
				if g[i]&^can != 0 {
					g[i] &= can
					changed = true
				}
			}
		}
	}
	return true
}

// setsOf lists the sets of different digits by how many there are and their sum.
var setsOf = func() (out [side + 1][46][]uint16) {
	for m := uint16(2); m <= anyDigit; m += 2 {
		sum := 0
		for r := m; r != 0; r &= r - 1 {
			sum += bits.TrailingZeros16(r)
		}
		n := bits.OnesCount16(m)
		out[n][sum] = append(out[n][sum], m)
	}
	return
}()

func (g *grid) done() bool {
	for _, m := range g {
		if bits.OnesCount16(m) != 1 {
			return false
		}
	}
	return true
}

func (g *grid) String() string {
	b := make([]byte, cells)
	for i, m := range g {
		b[i] = '.'
		if bits.OnesCount16(m) == 1 {
			b[i] = byte('0' + bits.TrailingZeros16(m))
		}
	}
	return string(b)
}

// maxVisits bounds a search, so that a bad puzzle can't take for ever.
const maxVisits = 200_000

var (
	errNoSolution  = errors.New("no solution")
	errMany        = errors.New("more than one solution")
	errTooManyWays = errors.New("too hard to check")
)

// Solve finds a puzzle's solution, or an error if it doesn't have exactly
// one. Guesses is how many positions it had to try: a rough measure of how
// hard the puzzle is.
func Solve(s *Sudoku) (solution string, guesses int, err error) {
	v := newSolver(s)
	var found []string
	v.search(start(s.Givens), &found)
	switch {
	case len(found) > 1:
		return "", v.visited, errMany
	case v.visited >= maxVisits:
		return "", v.visited, errTooManyWays
	case len(found) == 0:
		return "", v.visited, errNoSolution
	}
	return found[0], v.visited, nil
}

func (v *solver) search(g *grid, found *[]string) {
	if v.visited++; v.visited >= maxVisits || !v.settle(g) {
		return
	}
	at, least := -1, side+1
	for i, m := range g {
		if n := bits.OnesCount16(m); n > 1 && n < least {
			at, least = i, n
		}
	}
	if at < 0 {
		*found = append(*found, g.String())
		return
	}
	for m := g[at]; m != 0 && len(*found) < 2; m &= m - 1 {
		next := *g
		next[at] = m & -m
		v.search(&next, found)
	}
}
