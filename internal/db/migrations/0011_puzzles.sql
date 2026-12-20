-- The overnight crosswords: one 'mini' and one 'daily' a day for the whole
-- server. cells is the filled grid, row after row, '#' for black; clues is a
-- JSON list in the grid's own order (all the Acrosses, then the Downs).
CREATE TABLE puzzles (
    id         INTEGER PRIMARY KEY,
    date       TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('mini', 'daily')),
    level      INTEGER NOT NULL,
    cells      TEXT NOT NULL,
    clues      TEXT NOT NULL,
    model      TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (date, kind)
);

-- What each reader has filled in: like cells, with '.' for an empty square.
CREATE TABLE puzzle_progress (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    puzzle_id  INTEGER NOT NULL REFERENCES puzzles(id) ON DELETE CASCADE,
    cells      TEXT NOT NULL,
    revealed   INTEGER NOT NULL DEFAULT 0, -- had some of it shown
    solved_at  TEXT,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (user_id, puzzle_id)
);
