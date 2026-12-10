-- Full article text and a lead image, fetched from the article's own page
-- after collecting. They live in their own columns, so collecting the feed
-- again (which refreshes title, body and data) doesn't throw them away.
-- text_status: '' not tried yet, 'ok' extracted, 'feed' the feed already
-- carried the full text, 'failed' the page couldn't be read (not retried).
ALTER TABLE items ADD COLUMN text TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN image TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN text_status TEXT NOT NULL DEFAULT ''
    CHECK (text_status IN ('', 'ok', 'feed', 'failed'));
CREATE INDEX items_text_todo ON items(source_id, text_status);

-- The printed article keeps its picture's address (served through the app,
-- never hot-linked, so the reader's browser only ever talks to the paper).
ALTER TABLE articles ADD COLUMN image TEXT NOT NULL DEFAULT '';

-- "Calm paper": leave out outrage, gossip and doom unless it matters to the
-- reader. On by default.
ALTER TABLE user_prefs ADD COLUMN calm INTEGER NOT NULL DEFAULT 1 CHECK (calm IN (0, 1));

-- A reader's Google connection (read-only Calendar and Gmail). The refresh
-- token is sealed with the master key; access tokens are never stored.
CREATE TABLE google_accounts (
    user_id        TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email          TEXT NOT NULL DEFAULT '',
    scopes         TEXT NOT NULL DEFAULT '',   -- space-separated, as granted
    refresh_sealed TEXT NOT NULL,
    status         TEXT NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'broken')),
    error          TEXT NOT NULL DEFAULT '',
    connected_at   TEXT NOT NULL,
    updated_at     TEXT NOT NULL
);
