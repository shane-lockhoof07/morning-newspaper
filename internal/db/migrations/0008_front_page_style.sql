-- How the reader wants the front page written ("keep it short on weekdays").
-- Separate from profile, which says what news they want: the front page isn't
-- shown that, or it explains why each story suits them.
ALTER TABLE user_prefs ADD COLUMN front_page_style TEXT NOT NULL DEFAULT '';
