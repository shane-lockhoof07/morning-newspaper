-- The overnight logic puzzles, one in each slot a day ('sudoku', 'easy'). They
-- have tables of their own, not rows in puzzles, because the release before
-- this one reads every row there as a crossword.
-- puzzle is JSON in the form its type wants (internal/logic); solution is what
-- a finished grid holds, square by square. credit and link say who made it.
CREATE TABLE logic_puzzles (
    id         INTEGER PRIMARY KEY,
    date       TEXT NOT NULL,
    slot       TEXT NOT NULL,
    type       TEXT NOT NULL,
    level      INTEGER NOT NULL,
    puzzle     TEXT NOT NULL,
    solution   TEXT NOT NULL,
    credit     TEXT NOT NULL DEFAULT '',
    link       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    UNIQUE (date, slot)
);

-- What each reader has filled in, as solution has it but with gaps, and the
-- small numbers they have noted in the squares of a number puzzle.
CREATE TABLE logic_progress (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    puzzle_id  INTEGER NOT NULL REFERENCES logic_puzzles(id) ON DELETE CASCADE,
    cells      TEXT NOT NULL,
    notes      TEXT NOT NULL DEFAULT '',
    revealed   INTEGER NOT NULL DEFAULT 0, -- had some of it shown
    solved_at  TEXT,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (user_id, puzzle_id)
);
