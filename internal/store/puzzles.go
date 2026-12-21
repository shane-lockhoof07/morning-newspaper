package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// PuzzleSettings turn the overnight crosswords on and say where they come
// from. They are server-wide and set by an admin.
type PuzzleSettings struct {
	Enabled bool   `json:"enabled"`
	Source  string `json:"source"` // one of PuzzleSources; empty: the first
	Model   string `json:"model"`  // for the AI's clues; empty: the writing model
}

// PuzzleSources are where the puzzles can come from: Crosshare, made by the AI
// when Crosshare has none; only Crosshare; or always made by the AI.
var PuzzleSources = []string{"crosshare", "crosshare-only", "ai"}

// From is where the puzzles come from.
func (p PuzzleSettings) From() string {
	if slices.Contains(PuzzleSources, p.Source) {
		return p.Source
	}
	return PuzzleSources[0]
}

func (s *Store) PuzzleSettings(ctx context.Context) (PuzzleSettings, error) {
	var p PuzzleSettings
	raw, err := s.setting(ctx, "puzzles")
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &p)
	}
	return p, err
}

func (s *Store) SavePuzzleSettings(ctx context.Context, p PuzzleSettings) error {
	if p.Source != "" && !slices.Contains(PuzzleSources, p.Source) {
		return invalid("unknown puzzle source")
	}
	if p.Model = strings.TrimSpace(p.Model); len(p.Model) > 200 {
		return invalid("model names are at most 200 characters")
	}
	b, _ := json.Marshal(p)
	return s.putSetting(ctx, "puzzles", string(b))
}

// Puzzle is one day's crossword.
type Puzzle struct {
	ID    int64
	Date  string // "2006-01-02"
	Kind  string // "mini" or "daily"
	Level int
	Cells string   // the solution, row after row; '#' is black
	Clues []string // the Acrosses, then the Downs
	Model string   // what wrote the clues, for a puzzle the AI made

	// A puzzle from Crosshare: its id there, title and author.
	Source, Title, Author string

	// One reader's progress (PuzzlesFor and PuzzleFor).
	Filled   string // like Cells, '.' for an empty square; "" if not begun
	Revealed bool
	Solved   bool
}

func (s *Store) SavePuzzle(ctx context.Context, p Puzzle) error {
	clues, err := json.Marshal(p.Clues)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO puzzles (date, kind, level, cells, clues, model, source, title, author, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Date, p.Kind, p.Level, p.Cells, string(clues), p.Model, p.Source, p.Title, p.Author, s.now())
	return err
}

func (s *Store) HasPuzzle(ctx context.Context, date, kind string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM puzzles WHERE date = ? AND kind = ?`, date, kind).Scan(&n)
	return n > 0, err
}

// UsedGrids are the solutions printed so far.
func (s *Store) UsedGrids(ctx context.Context, kind string) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT cells FROM puzzles WHERE kind = ?`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}

// UsedSources are the Crosshare puzzles fetched so far.
func (s *Store) UsedSources(ctx context.Context) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT source FROM puzzles WHERE source != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

const puzzleCols = `SELECT p.id, p.date, p.kind, p.level, p.cells, p.clues, p.model, p.source, p.title, p.author,
	COALESCE(g.cells, ''), COALESCE(g.revealed, 0), g.solved_at IS NOT NULL
	FROM puzzles p LEFT JOIN puzzle_progress g ON g.puzzle_id = p.id AND g.user_id = ? `

func scanPuzzle(row interface{ Scan(...any) error }) (*Puzzle, error) {
	var p Puzzle
	var clues string
	if err := row.Scan(&p.ID, &p.Date, &p.Kind, &p.Level, &p.Cells, &clues, &p.Model, &p.Source, &p.Title, &p.Author, &p.Filled, &p.Revealed, &p.Solved); err != nil {
		return nil, err
	}
	return &p, json.Unmarshal([]byte(clues), &p.Clues)
}

// PuzzlesFor lists the latest puzzles, newest day first and the mini before
// the daily, with the reader's progress. A date lists only that day's.
func (s *Store) PuzzlesFor(ctx context.Context, userID, date string, limit int) ([]Puzzle, error) {
	rows, err := s.DB.QueryContext(ctx, puzzleCols+`WHERE ? = '' OR p.date = ? ORDER BY p.date DESC, p.kind DESC LIMIT ?`, userID, date, date, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Puzzle
	for rows.Next() {
		p, err := scanPuzzle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) PuzzleFor(ctx context.Context, userID, date, kind string) (*Puzzle, error) {
	p, err := scanPuzzle(s.DB.QueryRowContext(ctx, puzzleCols+`WHERE p.date = ? AND p.kind = ?`, userID, date, kind))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// SavePuzzleProgress keeps what a reader has filled in. Revealed and solved
// stay set once they are, until the puzzle is cleared.
func (s *Store) SavePuzzleProgress(ctx context.Context, userID string, puzzleID int64, filled string, revealed, solved bool) error {
	var solvedAt any
	if solved {
		solvedAt = s.now()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO puzzle_progress (user_id, puzzle_id, cells, revealed, solved_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, puzzle_id) DO UPDATE SET cells = excluded.cells, revealed = MAX(revealed, excluded.revealed),
		solved_at = COALESCE(solved_at, excluded.solved_at), updated_at = excluded.updated_at`,
		userID, puzzleID, filled, b2i(revealed), solvedAt, s.now())
	return err
}

func (s *Store) ClearPuzzleProgress(ctx context.Context, userID string, puzzleID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM puzzle_progress WHERE user_id = ? AND puzzle_id = ?`, userID, puzzleID)
	return err
}
