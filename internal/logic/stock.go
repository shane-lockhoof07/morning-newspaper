package logic

import (
	"compress/gzip"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	var out []T
	for dec := json.NewDecoder(z); ; {
		var s T
		if err := dec.Decode(&s); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
}
