package logic

import (
	"errors"
	"fmt"
	"strings"
)

// FromTatham reads a sudoku from its game ID in Simon Tatham's Portable
// Puzzle Collection ("Solo" there), such as 3x3:a2_5..., 3x3k:... (killer) or
// 9j:... (jigsaw), and solves it: the ID has no solution in it.
func FromTatham(id string) (s *Sudoku, guesses int, err error) {
	params, desc, _ := strings.Cut(strings.TrimSpace(id), ":")
	parts := strings.Split(desc, ",")
	s = &Sudoku{}
	want := 1
	switch params {
	case "3x3":
		s.Type = Classic
	case "3x3k":
		s.Type, want = Killer, 3
	case "9j":
		s.Type, want = Jigsaw, 2
	default:
		return nil, 0, fmt.Errorf("don't know the puzzle %q", params)
	}
	if len(parts) != want {
		return nil, 0, fmt.Errorf("%d parts, not %d", len(parts), want)
	}
	nums, err := runs(parts[0], cells)
	if err != nil {
		return nil, 0, err
	}
	b := make([]byte, cells)
	for i, n := range nums {
		if b[i] = '.'; n > side {
			return nil, 0, fmt.Errorf("a given of %d", n)
		} else if n > 0 {
			b[i] = byte('0' + n)
		}
	}
	s.Givens = string(b)
	if want > 1 {
		groups, err := tathamGroups(parts[1])
		if err != nil {
			return nil, 0, err
		}
		if s.Type == Jigsaw {
			if len(groups) != side {
				return nil, 0, fmt.Errorf("%d regions", len(groups))
			}
			r := make([]byte, cells)
			for n, g := range groups {
				for _, i := range g {
					r[i] = byte('a' + n)
				}
			}
			s.Regions = string(r)
		} else {
			sums, err := runs(parts[2], cells)
			if err != nil {
				return nil, 0, err
			}
			for _, g := range groups {
				if sums[g[0]] == 0 || sums[g[0]] > 45 || len(g) > side {
					return nil, 0, errors.New("a cage without a good sum")
				}
				s.Cages = append(s.Cages, Cage{Sum: sums[g[0]], Cells: g})
			}
		}
	}
	s.Solution, guesses, err = Solve(s)
	return s, guesses, err
}

// tathamGroups reads how the grid is divided: the edges between squares, all
// those between columns and then all those between rows, as the runs without
// a line that come before each line.
func tathamGroups(text string) ([][]int, error) {
	const edges = 2 * side * (side - 1)
	group := make([]int, cells)
	for i := range group {
		group[i] = i
	}
	pos := 0
	for _, c := range text {
		run := 0
		if c >= 'a' && c <= 'z' {
			run = int(c-'a') + 1
		} else if c != '_' {
			return nil, fmt.Errorf("a %q in the lines", c)
		}
		if c == 'z' {
			run = 25 // a long run, with no line after this part of it
		}
		for range run {
			if pos >= edges {
				return nil, errors.New("too many lines")
			}
			a, b := pos/(side-1)*side+pos%(side-1), 0
			if b = a + 1; pos >= edges/2 {
				p := pos - edges/2
				a = p%(side-1)*side + p/(side-1)
				b = a + side
			}
			from, to := max(group[a], group[b]), min(group[a], group[b])
			for i := range group {
				if group[i] == from {
					group[i] = to
				}
			}
			pos++
		}
		if c != 'z' {
			pos++
		}
	}
	if pos != edges+1 {
		return nil, fmt.Errorf("%d lines, not %d", pos-1, edges)
	}
	var out [][]int
	at := map[int]int{}
	for i, g := range group {
		n, ok := at[g]
		if !ok {
			n, at[g] = len(out), len(out)
			out = append(out, nil)
		}
		out[n] = append(out[n], i)
	}
	return out, nil
}
