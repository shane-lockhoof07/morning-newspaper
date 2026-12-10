-- Feedback must outlive the article it was given on: rebuilding today's paper
-- replaces its articles, and the learning step needs what was liked even
-- after old editions are cleaned up. So feedback keeps its own copy of the
-- headline, topic and source, and the article link becomes optional.
-- (No release has stored feedback yet, so the table is simply recreated.)
DROP TABLE feedback;

CREATE TABLE feedback (
    id         INTEGER PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id INTEGER REFERENCES articles(id) ON DELETE SET NULL,
    item_id    INTEGER REFERENCES items(id) ON DELETE SET NULL,
    source_id  INTEGER REFERENCES sources(id) ON DELETE SET NULL,
    url        TEXT NOT NULL DEFAULT '',
    headline   TEXT NOT NULL,
    topic      TEXT NOT NULL DEFAULT '',
    kind       TEXT NOT NULL CHECK (kind IN ('up', 'down', 'more', 'less', 'clear')),
    created_at TEXT NOT NULL
);
CREATE INDEX feedback_user ON feedback(user_id, created_at);
CREATE INDEX feedback_article ON feedback(article_id);

-- Articles remember which source they came from, for per-source learning.
ALTER TABLE articles ADD COLUMN source_id INTEGER REFERENCES sources(id) ON DELETE SET NULL;
ALTER TABLE articles ADD COLUMN source_name TEXT NOT NULL DEFAULT '';
ALTER TABLE articles ADD COLUMN published_at TEXT;
