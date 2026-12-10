-- Learning from ratings.
--
-- embeddings caches the vectors of texts (story headlines and openings) by a
-- hash of the model and text, so a liked story is embedded once, not every
-- night. Rows not used for 90 days are deleted.
CREATE TABLE embeddings (
    key       TEXT PRIMARY KEY,           -- sha256(model + "\x00" + text)
    model     TEXT NOT NULL,
    vec       BLOB NOT NULL,              -- little-endian float32s
    used_at   TEXT NOT NULL
);

-- The "what it has learned about you" note is rewritten weekly by the
-- model. learned_by_model is the note as the model last wrote it: if the
-- reader's note differs, they edited it, and the model keeps their changes.
ALTER TABLE user_prefs ADD COLUMN learned_at TEXT NOT NULL DEFAULT '';
ALTER TABLE user_prefs ADD COLUMN learned_by_model TEXT NOT NULL DEFAULT '';
