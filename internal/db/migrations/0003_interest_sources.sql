-- migrate:foreign-keys-off
-- Adds the "search" source kind: an interest the reader describes in their own
-- words, found by a news search instead of a fixed feed. SQLite can't alter a
-- CHECK constraint, so sources is rebuilt the documented way (foreign keys off
-- for the duration, then verified before commit), keeping every id so items,
-- articles and feedback still point at the right rows.
CREATE TABLE sources_new (
    id          INTEGER PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('weather', 'rss', 'search', 'workout', 'google_calendar', 'gmail')),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    config      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config)),
    privacy     TEXT NOT NULL CHECK (privacy IN ('public', 'private')),
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at  TEXT NOT NULL,
    last_run_at TEXT,
    last_status TEXT CHECK (last_status IN ('ok', 'error')),
    last_error  TEXT NOT NULL DEFAULT ''
);
INSERT INTO sources_new (id, user_id, kind, name, config, privacy, enabled, created_at, last_run_at, last_status, last_error)
    SELECT id, user_id, kind, name, config, privacy, enabled, created_at, last_run_at, last_status, last_error FROM sources;
DROP TABLE sources;
ALTER TABLE sources_new RENAME TO sources;
CREATE INDEX sources_user ON sources(user_id);
