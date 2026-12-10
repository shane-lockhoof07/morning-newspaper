-- Mail has its own feedback, kept apart from the news ratings: those reach
-- news prompts (which may go to the cloud) and the weekly learned note.
-- feedback.section is the kind of section the rated article was in ('mail'
-- for an email); sender is who an email was from.
ALTER TABLE feedback ADD COLUMN section TEXT NOT NULL DEFAULT '';
ALTER TABLE feedback ADD COLUMN sender TEXT NOT NULL DEFAULT '';
UPDATE feedback SET section = COALESCE((SELECT sc.kind FROM articles a JOIN sections sc ON sc.id = a.section_id
    WHERE a.id = feedback.article_id), '');

-- What the reader says about their mail, in their own words.
ALTER TABLE user_prefs ADD COLUMN mail_note TEXT NOT NULL DEFAULT '';

-- Senders whose mail never reaches the paper.
CREATE TABLE mail_hidden (
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    address    TEXT NOT NULL,
    name       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, address)
);
