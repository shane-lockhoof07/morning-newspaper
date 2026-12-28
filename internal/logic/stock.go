package logic

import (
	"compress/gzip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

//go:embed stock
var stockFS embed.FS

// Tapped are the kinds from Simon Tatham's collection other than sudoku.
var Tapped = []string{Rectangles, Towers, Tracks, LightUp, Tents, Pattern, Map, Bridges, Untangle, Galaxies}

// Stocked is a line of the sudoku stock: a puzzle and the level it's for.
type Stocked struct {
	Level int `json:"level"`
	*Sudoku
}

// Own is a line of a household's own file of sudoku (ReadOwn), with who made
// it and where it's from.
type Own struct {
	Stocked
	Credit string `json:"credit"`
	Link   string `json:"link"`
}

// ReadOwn reads a file of sudoku, a JSON object for each (gzipped if its name
// ends in .gz), and checks them all: one that is wrong refuses the file. It
// doesn't check that a puzzle has no other solution.
func ReadOwn(path string) ([]Own, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		if r, err = gzip.NewReader(f); err != nil {
			return nil, err
		}
	}
	out, err := readLines[Own](r)
	if err != nil {
		return nil, err
	}
	for i, o := range out {
		switch {
		case o.Sudoku == nil:
			err = errors.New("no puzzle")
		case !slices.Contains(Types, o.Type):
			err = fmt.Errorf("a sudoku can't be %q", o.Type)
		case o.Level < 1 || o.Level > 7:
			err = errors.New("the level goes from 1 (Monday) to 7 (Sunday)")
		case o.Credit == "" || !strings.HasPrefix(o.Link, "https://"):
			err = errors.New("it needs a credit, and a link that starts with https://")
		default:
			err = o.QuickCheck()
		}
		if err != nil {
			return nil, fmt.Errorf("puzzle %d: %w", i+1, err)
		}
	}
	return out, nil
}

// StockedGame is a line of the rest of the stock: a game ID and its solution.
type StockedGame struct {
	Level    int    `json:"level"`
	Game     string `json:"game"`
	Solution string `json:"solution"`
}

// NewStocked reads a game ID and the move that solves it, and checks that it
// does.
func NewStocked(kind, id, move string, level int) (StockedGame, error) {
	out := StockedGame{Level: level, Game: id}
	switch kind {
	case Towers:
		t, err := OpenTowers(id)
		if err != nil || len(move) == 0 {
			return out, fmt.Errorf("towers: %v", err)
		}
		out.Solution = move[1:]
		return out, t.Verify(out.Solution)
	case Untangle:
		t, err := OpenTangle(id)
		if err != nil {
			return out, err
		}
		p, err := t.Answer(move)
		out.Solution = WritePoints(p)
		return out, err
	}
	g, err := Open(kind, id)
	if err != nil {
		return out, err
	}
	if out.Solution, err = g.Answer(move); err != nil {
		return out, err
	}
	return out, g.Verify(out.Solution)
}

// Stock lists the shipped sudoku of a type.
func Stock(kind string) ([]Stocked, error) { return readStock[Stocked](kind) }

// Games lists the shipped puzzles of another kind.
func Games(kind string) ([]StockedGame, error) { return readStock[StockedGame](kind) }

func readStock[T any](kind string) ([]T, error) {
	f, err := stockFS.Open("stock/" + kind + ".jsonl.gz")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	return readLines[T](z)
}

func readLines[T any](r io.Reader) ([]T, error) {
	var out []T
	for dec := json.NewDecoder(r); ; {
		var s T
		if err := dec.Decode(&s); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
}
