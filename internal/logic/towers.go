package logic

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Skyline is a towers puzzle: numbers to fill in, as in a sudoku.
type Skyline struct {
	Size   int
	Clues  [4][]string // above, below, left and right; "" for none
	Givens string      // '.' for an empty square
}

// OpenTowers reads a towers game ID.
func OpenTowers(id string) (*Skyline, error) {
	params, desc, _ := strings.Cut(id, ":")
	n, err := strconv.Atoi(params)
	if err != nil || n < 3 || n > 9 {
		return nil, fmt.Errorf("a size of %q", params)
	}
	clues, grid, _ := strings.Cut(desc, ",")
	list := strings.Split(clues, "/")
	if len(list) != 4*n {
		return nil, fmt.Errorf("%d clues", len(list))
	}
	t := &Skyline{Size: n, Givens: strings.Repeat(".", n*n)}
	for i, c := range list {
		if c != "" && (len(c) != 1 || c[0] < '1' || int(c[0]-'0') > n) {
			return nil, fmt.Errorf("a clue of %q", c)
		}
		t.Clues[i/n] = append(t.Clues[i/n], c)
	}
	if grid != "" {
		nums, err := runs(grid, n*n)
		if err != nil {
			return nil, err
		}
		b := []byte(t.Givens)
		for i, v := range nums {
			if v > n {
				return nil, fmt.Errorf("a tower of %d", v)
			} else if v > 0 {
				b[i] = byte('0' + v)
			}
		}
		t.Givens = string(b)
	}
	return t, nil
}

// Verify says which rule a finished grid breaks, if any.
func (t *Skyline) Verify(solution string) error {
	n := t.Size
	if len(solution) != n*n {
		return errors.New("the wrong number of squares")
	}
	for i := range solution {
		if solution[i] < '1' || int(solution[i]-'0') > n || t.Givens[i] != '.' && t.Givens[i] != solution[i] {
			return errors.New("a square that can't be so")
		}
	}
	for k := range n {
		for side, line := range [4][2]int{{k, n}, {(n-1)*n + k, -n}, {k * n, 1}, {k*n + n - 1, -1}} {
			seen, tallest, visible := map[byte]bool{}, byte('0'), 0
			for i := range n {
				v := solution[line[0]+i*line[1]]
				if seen[v] {
					return errors.New("a height twice in a line")
				}
				seen[v] = true
				if v > tallest {
					tallest, visible = v, visible+1
				}
			}
			if c := t.Clues[side][k]; c != "" && c != strconv.Itoa(visible) {
				return errors.New("a clue that doesn't match")
			}
		}
	}
	return nil
}
