package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// SourceByID returns one source the user owns.
func (s *Store) SourceByID(ctx context.Context, userID string, id int64) (*Source, error) {
	list, err := s.querySources(ctx, `WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

// EnabledSources is every enabled source of every active user: the nightly
// collect run's work list.
func (s *Store) EnabledSources(ctx context.Context) ([]Source, error) {
	return s.querySources(ctx, `WHERE enabled = 1 AND user_id IN (SELECT id FROM users WHERE is_active = 1) ORDER BY user_id, id`)
}

// Item is one thing a collector found.
type Item struct {
	ExternalID  string
	URL         string
	Title       string
	Body        string
	Data        map[string]any
	PublishedAt time.Time // zero when the source gives no date
	Image       string    // a picture the source offers; the article page's own wins later
}

const (
	maxTitle = 500
	maxBody  = 20000
)

func clip(s string, n int) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// SaveItems upserts a source's items and returns how many were new. An item
// seen again is refreshed (a forecast changes during the day; a feed may
// correct a headline).
func (s *Store) SaveItems(ctx context.Context, sourceID int64, items []Item) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now()
	added := 0
	for _, it := range items {
		id := clip(it.ExternalID, 500)
		if id == "" {
			continue
		}
		data := "{}"
		if it.Data != nil {
			b, err := json.Marshal(it.Data)
			if err != nil {
				return 0, err
			}
			data = string(b)
		}
		var published any
		if !it.PublishedAt.IsZero() {
			published = it.PublishedAt.UTC().Format(time.RFC3339)
		}
		var existed int
		tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE source_id = ? AND external_id = ?`, sourceID, id).Scan(&existed)
		// The text and picture read off the article page are kept: the feed
		// only offers a picture until the page has been read.
		if _, err := tx.ExecContext(ctx, `INSERT INTO items (source_id, external_id, url, title, body, data, published_at, fetched_at, image)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(source_id, external_id) DO UPDATE SET url = excluded.url, title = excluded.title,
			body = excluded.body, data = excluded.data, published_at = excluded.published_at, fetched_at = excluded.fetched_at,
			image = CASE WHEN items.text_status = '' THEN excluded.image ELSE items.image END`,
			sourceID, id, clip(it.URL, 2000), clip(it.Title, maxTitle), clip(it.Body, maxBody), data, published, now, clipImage(it.Image)); err != nil {
			return 0, err
		}
		if existed == 0 {
			added++
		}
	}
	return added, tx.Commit()
}

// MarkSourceRun records the outcome of a collect. runErr is shown to the
// user, so it must already be a plain-language message.
func (s *Store) MarkSourceRun(ctx context.Context, sourceID int64, runErr string) error {
	status := "ok"
	if runErr != "" {
		status = "error"
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE sources SET last_run_at = ?, last_status = ?, last_error = ? WHERE id = ?`,
		s.now(), status, clip(runErr, 500), sourceID)
	return err
}

// PruneItems deletes items fetched before cutoff. Articles already printed
// keep their own copy of the headline and summary.
func (s *Store) PruneItems(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM items WHERE fetched_at < ?`, cutoff.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// clipImage keeps only a web address of sane length.
func clipImage(u string) string {
	u = strings.TrimSpace(u)
	if len(u) > 2000 || !(strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) {
		return ""
	}
	return u
}

// TextTodo is a story whose page hasn't been read yet.
type TextTodo struct {
	ID      int64
	URL     string
	Image   string
	BodyLen int
}

// ItemsNeedingText lists the newest untried stories of these sources,
// at most perSource of each, published (or fetched) since the cutoff, or
// since a week before it for a source that looks back a week.
func (s *Store) ItemsNeedingText(ctx context.Context, sourceIDs []int64, since time.Time, perSource int) ([]TextTodo, error) {
	if len(sourceIDs) == 0 {
		return nil, nil
	}
	ids, _ := json.Marshal(sourceIDs)
	rows, err := s.DB.QueryContext(ctx, `SELECT id, url, image, blen FROM (
		SELECT i.id, i.url, i.image, length(i.body) AS blen,
			row_number() OVER (PARTITION BY i.source_id ORDER BY COALESCE(i.published_at, i.fetched_at) DESC, i.id DESC) AS n
		FROM items i JOIN sources s ON s.id = i.source_id
		WHERE i.source_id IN (SELECT value FROM json_each(?)) AND s.kind IN ('rss', 'search')
			AND i.text_status = '' AND COALESCE(i.published_at, i.fetched_at) >= CASE WHEN `+reachSQL+` = ? THEN ? ELSE ? END)
		WHERE n <= ?`, string(ids), ReachWeek, since.Add(-Reach(ReachWeek)).UTC().Format(time.RFC3339), since.UTC().Format(time.RFC3339), perSource)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TextTodo
	for rows.Next() {
		var t TextTodo
		if err := rows.Scan(&t.ID, &t.URL, &t.Image, &t.BodyLen); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveItemText records what reading a story's page found.
func (s *Store) SaveItemText(ctx context.Context, id int64, status, text, image string) error {
	switch status {
	case "ok", "feed", "failed":
	default:
		return invalid("unknown text status %q", status)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE items SET text_status = ?, text = ?, image = ? WHERE id = ?`,
		status, clip(text, maxBody), clipImage(image), id)
	return err
}
