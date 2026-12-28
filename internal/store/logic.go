package store

import (
	"context"
	"database/sql"
	"errors"
)

// LogicPuzzle is one day's logic puzzle in a slot, such as the sudoku.
type LogicPuzzle struct {
	ID         int64
	Date       string // "2006-01-02"
	Slot, Type string // "sudoku" and "killer", or "easy" and "tents"
	Level      int    // 1 (Monday) to 7 (Sunday)
	Puzzle     string // JSON, as internal/logic has it
	Solution   string
	Credit     string // who or what made it
	Link       string // and where to find them

	// One reader's progress (LogicFor and LogicPuzzleFor).
	Filled   string // like Solution, with gaps; "" if not begun
	Notes    string // small numbers noted in the squares
	Revealed bool
	Solved   bool
}

func (s *Store) SaveLogic(ctx context.Context, p LogicPuzzle) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO logic_puzzles (date, slot, type, level, puzzle, solution, credit, link, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Date, p.Slot, p.Type, p.Level, p.Puzzle, p.Solution, p.Credit, p.Link, s.now())
	return err
}

func (s *Store) HasLogic(ctx context.Context, date, slot string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM logic_puzzles WHERE date = ? AND slot = ?`, date, slot).Scan(&n)
	return n > 0, err
}

// UsedLogic are the solutions printed so far of a type of puzzle.
func (s *Store) UsedLogic(ctx context.Context, kind string) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT solution FROM logic_puzzles WHERE type = ?`, kind)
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

const logicCols = `SELECT p.id, p.date, p.slot, p.type, p.level, p.puzzle, p.solution, p.credit, p.link,
	COALESCE(g.cells, ''), COALESCE(g.notes, ''), COALESCE(g.revealed, 0), g.solved_at IS NOT NULL
	FROM logic_puzzles p LEFT JOIN logic_progress g ON g.puzzle_id = p.id AND g.user_id = ? `

func scanLogic(row interface{ Scan(...any) error }) (*LogicPuzzle, error) {
	var p LogicPuzzle
	err := row.Scan(&p.ID, &p.Date, &p.Slot, &p.Type, &p.Level, &p.Puzzle, &p.Solution, &p.Credit, &p.Link, &p.Filled, &p.Notes, &p.Revealed, &p.Solved)
	return &p, err
}

// LogicFor lists the latest logic puzzles, newest day first, with the
// reader's progress. A date lists only that day's.
func (s *Store) LogicFor(ctx context.Context, userID, date string, limit int) ([]LogicPuzzle, error) {
	rows, err := s.DB.QueryContext(ctx, logicCols+`WHERE ? = '' OR p.date = ? ORDER BY p.date DESC, p.id LIMIT ?`, userID, date, date, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogicPuzzle
	for rows.Next() {
		p, err := scanLogic(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (s *Store) LogicPuzzleFor(ctx context.Context, userID, date, slot string) (*LogicPuzzle, error) {
	p, err := scanLogic(s.DB.QueryRowContext(ctx, logicCols+`WHERE p.date = ? AND p.slot = ?`, userID, date, slot))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// SaveLogicProgress keeps what a reader has filled in. Revealed and solved
// stay set once they are, until the puzzle is cleared.
func (s *Store) SaveLogicProgress(ctx context.Context, userID string, puzzleID int64, filled, notes string, revealed, solved bool) error {
	var solvedAt any
	if solved {
		solvedAt = s.now()
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO logic_progress (user_id, puzzle_id, cells, notes, revealed, solved_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, puzzle_id) DO UPDATE SET cells = excluded.cells, notes = excluded.notes, revealed = MAX(revealed, excluded.revealed),
		solved_at = COALESCE(solved_at, excluded.solved_at), updated_at = excluded.updated_at`,
		userID, puzzleID, filled, notes, b2i(revealed), solvedAt, s.now())
	return err
}

func (s *Store) ClearLogicProgress(ctx context.Context, userID string, puzzleID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM logic_progress WHERE user_id = ? AND puzzle_id = ?`, userID, puzzleID)
	return err
}
