-- A reader's private link to their paper for an e-reader whose browser
-- can't sign in or use today's HTTPS (an old Nook or Kobo): it shows only
-- the e-reader page and the EPUB. Only a hash of the link's secret is
-- kept; making a new link replaces the old one, and the old stops working.
CREATE TABLE reader_links (
    user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL UNIQUE,
    created_at   TEXT NOT NULL,
    last_used_at TEXT
);
