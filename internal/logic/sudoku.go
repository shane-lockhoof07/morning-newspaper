// Package logic holds the paper's logic puzzles: their rules, their stock and
// how to check them. The puzzles are made ahead of time on a PC
// (cmd/makesudoku), as the crossword grids are; the app only picks one a day.
package logic

import (
	"errors"
	"fmt"
	"strings"
)

// The kinds of sudoku, in the order the days take them.
const (
	Classic = "classic"
	Killer  = "killer"
	Kropki  = "kropki"
	Jigsaw  = "jigsaw"
)

// Types are the kinds of sudoku, in the order the days take them.
var Types = []string{Classic, Killer, Kropki, Jigsaw}

const (
	side  = 9
	cells = side * side
)

// Sudoku is a puzzle. Squares are numbered row after row.
type Sudoku struct {
	Type     string `json:"type"`
	Givens   string `json:"givens"`            // '1' to '9', '.' for an empty square
	Solution string `json:"solution"`          // '1' to '9'
	Regions  string `json:"regions,omitempty"` // a jigsaw's regions, 'a' to 'i'
	Cages    []Cage `json:"cages,omitempty"`   // a killer's cages
	Dots     []Dot  `json:"dots,omitempty"`    // a kropki's dots: all there are
}

// Cage is a killer's group of squares, the first in reading order first.
type Cage struct {
	Sum   int   `json:"sum"`
	Cells []int `json:"cells"`
}

// Dot sits between squares A and B, B to the right of A or below it.
type Dot struct {
	A     int  `json:"a"`
	B     int  `json:"b"`
	Black bool `json:"black,omitempty"`
}

// Region is the box or jigsaw region a square is in, 0 to 8.
func (s *Sudoku) Region(cell int) int {
	if s.Regions != "" {
		return int(s.Regions[cell] - 'a')
	}
	return cell/side/3*3 + cell%side/3
}

// Check says what is wrong with a puzzle, if anything: it has to be well
// formed, with exactly one solution, the one it names.
func (s *Sudoku) Check() error {
	if err := s.wellFormed(); err != nil {
		return err
	}
	found, _, err := Solve(s)
	if err != nil {
		return err
	}
	if found != s.Solution {
		return errors.New("the solution isn't the puzzle's")
	}
	return nil
}

// QuickCheck is Check without looking for other solutions, which can take a
// second for a hard killer: the named one has to follow all the rules.
func (s *Sudoku) QuickCheck() error {
	if err := s.wellFormed(); err != nil {
		return err
	}
	filled := *s
	filled.Givens = s.Solution
	if _, _, err := Solve(&filled); err != nil {
		return errors.New("the solution breaks the rules")
	}
	return nil
}

func (s *Sudoku) wellFormed() error {
	if len(s.Givens) != cells || len(s.Solution) != cells || strings.Trim(s.Givens, ".123456789") != "" || strings.Trim(s.Solution, "123456789") != "" {
		return errors.New("the grid isn't 81 digits")
	}
	for i := range cells {
		if s.Givens[i] != '.' && s.Givens[i] != s.Solution[i] {
			return errors.New("a given isn't in the solution")
		}
	}
	if (s.Type == Jigsaw) != (s.Regions != "") || (s.Type == Killer) != (s.Cages != nil) || (s.Type == Kropki) != (s.Dots != nil) {
		return fmt.Errorf("a %s with the wrong parts", s.Type)
	}
	if s.Regions != "" {
		if len(s.Regions) != cells {
			return errors.New("the regions don't cover the grid")
		}
		for r := range side {
			if strings.Count(s.Regions, string(rune('a'+r))) != side {
				return fmt.Errorf("region %d doesn't have nine squares", r+1)
			}
		}
	}
	if s.Type == Killer {
		seen := map[int]bool{}
		for _, c := range s.Cages {
			for _, i := range c.Cells {
				if i < 0 || i >= cells || seen[i] {
					return errors.New("the cages overlap or leave the grid")
				}
				seen[i] = true
			}
		}
		if len(seen) != cells {
			return errors.New("the cages don't cover the grid")
		}
	}
	for _, d := range s.Dots {
		if d.A < 0 || d.B >= cells || d.B != d.A+side && (d.B != d.A+1 || d.B%side == 0) {
			return errors.New("a dot isn't between two neighbours")
		}
	}
	return nil
}
