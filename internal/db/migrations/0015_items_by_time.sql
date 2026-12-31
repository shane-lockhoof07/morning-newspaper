-- A source's items since a time, for the day's paper, and its newest one, for
-- the lists of sources. Items hold whole stories, so reading all of a source's
-- is slow. The expression must stay as the queries have it.
-- Only indexes, so the release before this one runs on it as it is.
CREATE INDEX items_source_fetched ON items(source_id, fetched_at);
CREATE INDEX items_latest ON items(source_id, COALESCE(published_at, fetched_at) DESC, id DESC);
