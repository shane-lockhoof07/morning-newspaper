-- An admin's invitation for one person to make their own account, so the
-- server can be reachable from the internet without open sign-ups. The
-- link's secret is shown once; only its hash is kept. Using it, or its
-- expiry, ends it.
CREATE TABLE invites (
    id         TEXT PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL DEFAULT '' CHECK (length(name) <= 100), -- who it's for, to fill in their name
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at    TEXT,
    used_by    TEXT REFERENCES users(id) ON DELETE SET NULL
);
