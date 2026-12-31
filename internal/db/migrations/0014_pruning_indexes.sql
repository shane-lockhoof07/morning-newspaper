-- Deleting old items looks for the articles and ratings that point to each
-- (ON DELETE SET NULL): without these it read both tables whole for every one.
-- Only indexes, so the release before this one runs on it as it is.
CREATE INDEX articles_item ON articles(item_id);
CREATE INDEX feedback_item ON feedback(item_id);
