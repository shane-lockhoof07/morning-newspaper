-- Users and sessions (same shape as the other homelab apps).
CREATE TABLE users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(username) BETWEEN 1 AND 64),
    display_name  TEXT NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
    password_hash TEXT NOT NULL,
    is_admin      INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
    is_active     INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
    created_at    TEXT NOT NULL
);

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY,           -- SHA-256 of the cookie token
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    user_agent   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);

-- Server-wide settings set by an admin in the UI (AI endpoints and the like).
-- Secrets in here are sealed with the master key (see internal/crypto).
CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

-- Per-user preferences.
CREATE TABLE user_prefs (
    user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    profile      TEXT NOT NULL DEFAULT '',   -- written by the user: what they care about
    learned_note TEXT NOT NULL DEFAULT '',   -- written by the model from feedback; editable
    cloud_mode   TEXT NOT NULL DEFAULT 'off' CHECK (cloud_mode IN ('off', 'public', 'all')),
    timezone     TEXT NOT NULL DEFAULT 'UTC',
    updated_at   TEXT NOT NULL
);

-- News topics and how much the user wants of each. Feedback nudges weight.
CREATE TABLE topics (
    id      INTEGER PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name    TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    weight  REAL NOT NULL DEFAULT 1.0 CHECK (weight BETWEEN 0 AND 3),
    UNIQUE (user_id, name)
);

-- Where items come from. config is kind-specific JSON. privacy decides
-- whether items may ever be sent to a cloud model.
CREATE TABLE sources (
    id          INTEGER PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('weather', 'rss', 'workout', 'google_calendar', 'gmail')),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    config      TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(config)),
    privacy     TEXT NOT NULL CHECK (privacy IN ('public', 'private')),
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at  TEXT NOT NULL,
    last_run_at TEXT,
    last_status TEXT CHECK (last_status IN ('ok', 'error')),
    last_error  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sources_user ON sources(user_id);

-- One fetched thing: an article, an event, a mail, a workout, a forecast.
CREATE TABLE items (
    id           INTEGER PRIMARY KEY,
    source_id    INTEGER NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    external_id  TEXT NOT NULL,
    url          TEXT NOT NULL DEFAULT '',
    title        TEXT NOT NULL DEFAULT '',
    body         TEXT NOT NULL DEFAULT '',
    data         TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(data)),
    published_at TEXT,
    fetched_at   TEXT NOT NULL,
    UNIQUE (source_id, external_id)
);
CREATE INDEX items_fetched ON items(fetched_at);

-- One morning's paper per user per day.
CREATE TABLE editions (
    id          INTEGER PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    date        TEXT NOT NULL CHECK (date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'ok', 'partial', 'failed')),
    created_at  TEXT NOT NULL,
    finished_at TEXT,
    UNIQUE (user_id, date)
);

-- A section records how it was written, so a failed one can be shown as
-- failed and regenerated on its own, locally or in the cloud.
CREATE TABLE sections (
    id         INTEGER PRIMARY KEY,
    edition_id INTEGER NOT NULL REFERENCES editions(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,
    position   INTEGER NOT NULL,
    needs_ai   INTEGER NOT NULL CHECK (needs_ai IN (0, 1)),
    status     TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'ok', 'failed', 'fallback')),
    provider   TEXT NOT NULL DEFAULT 'none' CHECK (provider IN ('local', 'cloud', 'none')),
    model      TEXT NOT NULL DEFAULT '',
    content    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(content)),
    error      TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    UNIQUE (edition_id, kind)
);

-- An article as printed in an edition; feedback attaches here.
CREATE TABLE articles (
    id         INTEGER PRIMARY KEY,
    section_id INTEGER NOT NULL REFERENCES sections(id) ON DELETE CASCADE,
    item_id    INTEGER REFERENCES items(id) ON DELETE SET NULL,
    position   INTEGER NOT NULL,
    headline   TEXT NOT NULL,
    summary    TEXT NOT NULL DEFAULT '',
    url        TEXT NOT NULL DEFAULT '',
    topic      TEXT NOT NULL DEFAULT '',
    score      REAL
);
CREATE INDEX articles_section ON articles(section_id);

CREATE TABLE feedback (
    id         INTEGER PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id INTEGER NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('up', 'down', 'more', 'less')),
    created_at TEXT NOT NULL
);
CREATE INDEX feedback_user ON feedback(user_id, created_at);
