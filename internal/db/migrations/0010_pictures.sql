-- A reader's own pictures for their paper: the header across the top of the
-- e-reader page ('masthead') and the cover ('cover': the first thing on the
-- e-reader page, and the EPUB's cover). Kept as the grey JPEG the paper
-- made of the upload, sized for e-readers.
CREATE TABLE pictures (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('masthead', 'cover')),
    data       BLOB NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (user_id, kind)
);
