// Package puzzle makes the paper's crosswords. Ordinary code fills the grids,
// ahead of time; a language model only writes the clues, because every letter
// of a grid has to work in two words at once and models are bad at that.
package puzzle

import (
	_ "embed"
	"fmt"
	"strings"
)

// Grid is a filled crossword: Size rows of Size cells, A to Z or '#' (black).
type Grid struct {
	Size  int
	Cells string
}

// Entry is one answer in a grid.
type Entry struct {
	Num      int
	Down     bool
	Row, Col int
	Answer   string
}

// Label is the entry's name in the clue list, such as "12 Across".
func (e Entry) Label() string {
	if e.Down {
		return fmt.Sprintf("%d Down", e.Num)
	}
	return fmt.Sprintf("%d Across", e.Num)
}

// ParseGrid reads a grid written as one line, row after row.
func ParseGrid(line string) (Grid, error) {
	line = strings.TrimSpace(line)
	g := Grid{Cells: line}
	for g.Size*g.Size < len(line) {
		g.Size++
	}
	if g.Size < 3 || g.Size*g.Size != len(line) {
		return Grid{}, fmt.Errorf("grid of %d cells isn't square", len(line))
	}
	for _, c := range line {
		if c != '#' && (c < 'A' || c > 'Z') {
			return Grid{}, fmt.Errorf("grid has a %q", c)
		}
	}
	seen := map[string]bool{}
	for _, e := range g.Entries() {
		if len(e.Answer) < 3 {
			return Grid{}, fmt.Errorf("%s is only %d long", e.Label(), len(e.Answer))
		}
		if seen[e.Answer] {
			return Grid{}, fmt.Errorf("%s is in the grid twice", e.Answer)
		}
		seen[e.Answer] = true
	}
	if len(seen) == 0 {
		return Grid{}, fmt.Errorf("the grid is empty")
	}
	return g, nil
}

func (g Grid) at(r, c int) byte {
	if r < 0 || c < 0 || r >= g.Size || c >= g.Size {
		return '#'
	}
	return g.Cells[r*g.Size+c]
}

// Entries lists the answers with the usual numbering: all the Acrosses, then
// all the Downs.
func (g Grid) Entries() []Entry {
	var across, down []Entry
	num := 0
	for r := range g.Size {
		for c := range g.Size {
			if g.at(r, c) == '#' {
				continue
			}
			a, d := g.at(r, c-1) == '#', g.at(r-1, c) == '#'
			if !a && !d {
				continue
			}
			num++
			if a {
				across = append(across, Entry{num, false, r, c, g.run(r, c, 0, 1)})
			}
			if d {
				down = append(down, Entry{num, true, r, c, g.run(r, c, 1, 0)})
			}
		}
	}
	return append(across, down...)
}

func (g Grid) run(r, c, dr, dc int) string {
	var b []byte
	for g.at(r, c) != '#' {
		b = append(b, g.at(r, c))
		r, c = r+dr, c+dc
	}
	return string(b)
}

//go:embed grids/sample-mini.txt
var sampleMini string

//go:embed grids/sample-daily.txt
var sampleDaily string

// SampleMinis and SampleDailies are a few finished grids for trying out clues.
func SampleMinis() ([]Grid, error)   { return parseAll(sampleMini) }
func SampleDailies() ([]Grid, error) { return parseAll(sampleDaily) }

func parseAll(s string) ([]Grid, error) {
	var out []Grid
	for i, line := range strings.Fields(s) {
		g, err := ParseGrid(line)
		if err != nil {
			return nil, fmt.Errorf("grid %d: %w", i+1, err)
		}
		out = append(out, g)
	}
	return out, nil
}
