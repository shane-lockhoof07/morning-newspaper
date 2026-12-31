package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DigestItem is a collected item with what the edition builder needs to
// know about its source.
type DigestItem struct {
	ID          int64
	SourceID    int64
	SourceKind  string
	SourceName  string
	Topic       string
	Description string // an interest's own words about what the reader wants, also for a feed in its section
	Reach       string // how far back its source looks (see Reach); "" for news
	Privacy     string
	URL         string
	Title       string
	Body        string
	Text        string // the full story, read off its page ("" if not read)
	Image       string // lead picture's address ("" if none)
	Data        map[string]any
	PublishedAt time.Time // zero when undated
	FetchedAt   time.Time
}

// Story is the best text there is for an item: the full story if its page
// was read, otherwise the feed's summary.
func (it DigestItem) Story() string {
	if len(it.Text) > len(it.Body) {
		return it.Text
	}
	return it.Body
}

// ItemsForEdition returns the user's items from enabled sources fetched
// since the cutoff, or as far back again as a source looks when it looks
// back further (see Reach), newest first.
func (s *Store) ItemsForEdition(ctx context.Context, userID string, since time.Time) ([]DigestItem, error) {
	// One bound for each source, so that its items are found by index.
	return s.digestItems(ctx, `WHERE s.user_id = ? AND s.enabled = 1 AND i.fetched_at >= CASE WHEN `+reachSQL+` = ? THEN ? ELSE ? END`,
		userID, ReachWeek, since.Add(-Reach(ReachWeek)).UTC().Format(time.RFC3339Nano), since.UTC().Format(time.RFC3339Nano))
}

// ItemsByIDs returns the user's items with these ids (in any source,
// enabled or not), newest first: a section's candidates, to rewrite it.
func (s *Store) ItemsByIDs(ctx context.Context, userID string, ids []int64) ([]DigestItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	b, _ := json.Marshal(ids)
	return s.digestItems(ctx, `WHERE s.user_id = ? AND i.id IN (SELECT value FROM json_each(?))`, userID, string(b))
}

func (s *Store) digestItems(ctx context.Context, where string, args ...any) ([]DigestItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, s.id, s.kind, s.name, COALESCE(json_extract(s.config, '$.topic'), ''),
		COALESCE(NULLIF(json_extract(s.config, '$.description'), ''), (SELECT json_extract(o.config, '$.description')
			FROM sources o WHERE o.user_id = s.user_id AND o.kind = 'search' AND COALESCE(json_extract(o.config, '$.site'), '') = ''
			AND lower(json_extract(o.config, '$.topic')) = lower(json_extract(s.config, '$.topic'))
			AND COALESCE(json_extract(o.config, '$.description'), '') <> '' ORDER BY o.id LIMIT 1), ''),
		`+reachSQL+`, s.privacy, i.url, i.title, i.body, i.text, i.image, i.data, COALESCE(i.published_at, ''), i.fetched_at
		FROM items i JOIN sources s ON s.id = i.source_id `+where+`
		AND NOT (s.kind = 'gmail' AND lower(COALESCE(json_extract(i.data, '$.address'), '')) IN
			(SELECT address FROM mail_hidden h WHERE h.user_id = s.user_id))
		ORDER BY COALESCE(i.published_at, i.fetched_at) DESC, i.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DigestItem
	for rows.Next() {
		var it DigestItem
		var data, pub, fetched string
		if err := rows.Scan(&it.ID, &it.SourceID, &it.SourceKind, &it.SourceName, &it.Topic, &it.Description, &it.Reach, &it.Privacy,
			&it.URL, &it.Title, &it.Body, &it.Text, &it.Image, &data, &pub, &fetched); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(data), &it.Data)
		it.PublishedAt, _ = time.Parse(time.RFC3339, pub)
		it.FetchedAt, _ = time.Parse(time.RFC3339Nano, fetched)
		out = append(out, it)
	}
	return out, rows.Err()
}

// SectionInput is one section of an edition being saved.
type SectionInput struct {
	Kind     string // "weather", "news:<topic>", ...
	NeedsAI  bool
	Status   string // ok, failed, fallback, pending
	Provider string // local, cloud, none
	Model    string
	Content  map[string]any
	Error    string
	Articles []ArticleInput
}

type ArticleInput struct {
	ItemID      int64
	SourceID    int64
	SourceName  string
	Headline    string
	Summary     string
	URL         string
	Topic       string
	Score       float64
	PublishedAt time.Time
	Image       string // picture address, served through the app
}

// SaveEdition writes the user's edition for date, replacing an earlier one
// for the same date. Feedback on replaced articles is kept (it holds its own
// copy of the headline).
func (s *Store) SaveEdition(ctx context.Context, userID, date string, sections []SectionInput) (int64, error) {
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return 0, invalid("bad edition date %q", date)
	}
	var statuses []string
	for _, sec := range sections {
		statuses = append(statuses, sec.Status)
	}
	status := editionStatus(statuses)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := s.now()
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO editions (user_id, date, status, created_at, finished_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id, date) DO UPDATE SET status = excluded.status, created_at = excluded.created_at,
		finished_at = excluded.finished_at RETURNING id`, userID, date, status, now, now).Scan(&id)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sections WHERE edition_id = ?`, id); err != nil {
		return 0, err
	}
	for pos, sec := range sections {
		content := "{}"
		if sec.Content != nil {
			b, err := json.Marshal(sec.Content)
			if err != nil {
				return 0, err
			}
			content = string(b)
		}
		if sec.Provider == "" {
			sec.Provider = "none"
		}
		if sec.Status == "" {
			sec.Status = "ok"
		}
		var secID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO sections (edition_id, kind, position, needs_ai, status, provider, model, content, error, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, id, sec.Kind, pos, b2i(sec.NeedsAI), sec.Status, sec.Provider,
			sec.Model, content, clip(sec.Error, 1000), now).Scan(&secID); err != nil {
			return 0, err
		}
		if err := insertArticles(ctx, tx, secID, sec.Articles); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// editionStatus sums up its sections: pending while any is being written,
// partial when any is failed or a plain fallback, ok otherwise.
func editionStatus(sections []string) string {
	status := "ok"
	for _, st := range sections {
		switch {
		case st == "pending":
			return "pending"
		case st == "failed" || st == "fallback":
			status = "partial"
		}
	}
	return status
}

func insertArticles(ctx context.Context, tx *sql.Tx, secID int64, arts []ArticleInput) error {
	for apos, a := range arts {
		var item, src, pub any
		if a.ItemID > 0 {
			item = a.ItemID
		}
		if a.SourceID > 0 {
			src = a.SourceID
		}
		if !a.PublishedAt.IsZero() {
			pub = a.PublishedAt.UTC().Format(time.RFC3339)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO articles (section_id, item_id, position, headline, summary, url, topic, score,
			source_id, source_name, published_at, image) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			secID, item, apos, clip(a.Headline, maxTitle), clip(a.Summary, 4000), clip(a.URL, 2000), clip(a.Topic, 60),
			a.Score, src, clip(a.SourceName, 100), pub, clipImage(a.Image)); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceSection rewrites one section of the user's edition for date in
// place: same position, new status, content and articles. Ratings on the
// articles it replaces keep their own copy of the headline.
func (s *Store) ReplaceSection(ctx context.Context, userID, date string, sec SectionInput) error {
	content := "{}"
	if sec.Content != nil {
		b, err := json.Marshal(sec.Content)
		if err != nil {
			return err
		}
		content = string(b)
	}
	if sec.Provider == "" {
		sec.Provider = "none"
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var edID, secID int64
	err = tx.QueryRowContext(ctx, `SELECT e.id, sc.id FROM sections sc JOIN editions e ON e.id = sc.edition_id
		WHERE e.user_id = ? AND e.date = ? AND sc.kind = ?`, userID, date, sec.Kind).Scan(&edID, &secID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sections SET status = ?, provider = ?, model = ?, content = ?, error = ?, updated_at = ?
		WHERE id = ?`, sec.Status, sec.Provider, clip(sec.Model, 200), content, clip(sec.Error, 1000), s.now(), secID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM articles WHERE section_id = ?`, secID); err != nil {
		return err
	}
	if err := insertArticles(ctx, tx, secID, sec.Articles); err != nil {
		return err
	}
	if err := refreshEditionStatus(ctx, tx, edID, s.now()); err != nil {
		return err
	}
	return tx.Commit()
}

func refreshEditionStatus(ctx context.Context, tx *sql.Tx, edID int64, now string) error {
	rows, err := tx.QueryContext(ctx, `SELECT status FROM sections WHERE edition_id = ?`, edID)
	if err != nil {
		return err
	}
	var sts []string
	for rows.Next() {
		var st string
		rows.Scan(&st)
		sts = append(sts, st)
	}
	rows.Close()
	_, err = tx.ExecContext(ctx, `UPDATE editions SET status = ?, finished_at = ? WHERE id = ?`, editionStatus(sts), now, edID)
	return err
}

// MarkSections sets the status of some sections of the user's edition for
// date (all sections needing AI when kinds is empty), e.g. to "pending"
// before they are rewritten.
func (s *Store) MarkSections(ctx context.Context, userID, date string, kinds []string, status, errMsg string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var edID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM editions WHERE user_id = ? AND date = ?`, userID, date).Scan(&edID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	b, _ := json.Marshal(kinds)
	if _, err := tx.ExecContext(ctx, `UPDATE sections SET status = ?, error = ?, updated_at = ?
		WHERE edition_id = ? AND needs_ai = 1 AND (json_array_length(?) = 0 OR kind IN (SELECT value FROM json_each(?)))`,
		status, clip(errMsg, 1000), s.now(), edID, string(b), string(b)); err != nil {
		return err
	}
	if err := refreshEditionStatus(ctx, tx, edID, s.now()); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetPending marks sections left "pending" by a stopped process as failed,
// so the reader can regenerate them. Run at start-up.
func (s *Store) ResetPending(ctx context.Context) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT edition_id FROM sections WHERE status = 'pending'`)
	if err != nil {
		return err
	}
	var eds []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		eds = append(eds, id)
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `UPDATE sections SET status = 'failed', error = 'The writing was interrupted (the app restarted).'
		WHERE status = 'pending'`); err != nil {
		return err
	}
	for _, id := range eds {
		if err := refreshEditionStatus(ctx, tx, id, s.now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Rating is a past rating, for telling the model what the reader likes.
type Rating struct {
	Headline string
	Topic    string
	Up       bool
}

// RecentRatings returns the reader's latest standing rating per headline,
// newest first.
func (s *Store) RecentRatings(ctx context.Context, userID string, limit int) ([]Rating, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT headline, topic, kind FROM feedback f
		WHERE user_id = ? AND section <> 'mail' AND kind IN ('up', 'down', 'clear') AND id = (SELECT MAX(id) FROM feedback g
			WHERE g.user_id = f.user_id AND g.headline = f.headline AND g.kind IN ('up', 'down', 'clear'))
		ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rating
	for rows.Next() {
		var r Rating
		var kind string
		if err := rows.Scan(&r.Headline, &r.Topic, &kind); err != nil {
			return nil, err
		}
		if kind == "clear" {
			continue
		}
		r.Up = kind == "up"
		out = append(out, r)
	}
	return out, rows.Err()
}

// Edition is a stored paper, ready to render.
type Edition struct {
	ID        int64
	Date      string
	Status    string
	CreatedAt time.Time
	Sections  []Section
}

type Section struct {
	ID       int64
	Kind     string
	NeedsAI  bool
	Status   string
	Provider string
	Model    string
	Content  map[string]any
	Error    string
	Articles []Article
}

type Article struct {
	ID          int64
	ItemID      int64
	SourceID    int64
	Headline    string
	Summary     string
	URL         string
	Topic       string
	SourceName  string
	PublishedAt time.Time
	Image       string // picture address ("" if none); shown via /img/{id}
	Feedback    string // the reader's current rating: "up", "down" or ""
}

// StoryTexts returns the full text of the news stories in the user's
// edition whose own pages were read, by article id: for the e-reader
// versions, which carry the whole story because an old reader's browser
// often can't open the publisher's site. Stories without one are left out.
func (s *Store) StoryTexts(ctx context.Context, userID string, editionID int64) (map[int64]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id, i.text FROM articles a
		JOIN sections sc ON sc.id = a.section_id JOIN editions e ON e.id = sc.edition_id
		JOIN items i ON i.id = a.item_id
		WHERE e.user_id = ? AND e.id = ? AND sc.kind LIKE 'news:%' AND i.text_status = 'ok' AND i.text <> ''`, userID, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, err
		}
		out[id] = text
	}
	return out, rows.Err()
}

// EditionByDate returns the user's edition for date with the user's own
// ratings, or ErrNotFound.
func (s *Store) EditionByDate(ctx context.Context, userID, date string) (*Edition, error) {
	e := &Edition{}
	var created string
	err := s.DB.QueryRowContext(ctx, `SELECT id, date, status, created_at FROM editions WHERE user_id = ? AND date = ?`,
		userID, date).Scan(&e.ID, &e.Date, &e.Status, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	rows, err := s.DB.QueryContext(ctx, `SELECT id, kind, needs_ai, status, provider, model, content, error
		FROM sections WHERE edition_id = ? ORDER BY position`, e.ID)
	if err != nil {
		return nil, err
	}
	index := map[int64]int{}
	for rows.Next() {
		var sec Section
		var needs int
		var content string
		if err := rows.Scan(&sec.ID, &sec.Kind, &needs, &sec.Status, &sec.Provider, &sec.Model, &content, &sec.Error); err != nil {
			rows.Close()
			return nil, err
		}
		sec.NeedsAI = needs == 1
		json.Unmarshal([]byte(content), &sec.Content)
		index[sec.ID] = len(e.Sections)
		e.Sections = append(e.Sections, sec)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The latest rating per article wins; "clear" means none.
	arows, err := s.DB.QueryContext(ctx, `SELECT a.section_id, a.id, COALESCE(a.item_id, 0), COALESCE(a.source_id, 0),
		a.headline, a.summary, a.url, a.topic, a.source_name, COALESCE(a.published_at, ''), a.image,
		COALESCE((SELECT f.kind FROM feedback f WHERE f.article_id = a.id AND f.user_id = ? AND f.kind IN ('up', 'down', 'clear')
			ORDER BY f.id DESC LIMIT 1), '')
		FROM articles a JOIN sections sc ON sc.id = a.section_id
		WHERE sc.edition_id = ? ORDER BY a.section_id, a.position`, userID, e.ID)
	if err != nil {
		return nil, err
	}
	defer arows.Close()
	for arows.Next() {
		var secID int64
		var a Article
		var pub string
		if err := arows.Scan(&secID, &a.ID, &a.ItemID, &a.SourceID, &a.Headline, &a.Summary, &a.URL, &a.Topic, &a.SourceName, &pub, &a.Image, &a.Feedback); err != nil {
			return nil, err
		}
		if a.Feedback == "clear" {
			a.Feedback = ""
		}
		a.PublishedAt, _ = time.Parse(time.RFC3339, pub)
		if i, ok := index[secID]; ok {
			e.Sections[i].Articles = append(e.Sections[i].Articles, a)
		}
	}
	return e, arows.Err()
}

// EditionDates lists the user's editions, newest first.
func (s *Store) EditionDates(ctx context.Context, userID string, limit int) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT date FROM editions WHERE user_id = ? ORDER BY date DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RecordFeedback stores a rating on an article in one of the user's own
// editions and returns the edition's date. kind "clear" withdraws a rating.
func (s *Store) RecordFeedback(ctx context.Context, userID string, articleID int64, kind string) (string, error) {
	switch kind {
	case "up", "down", "more", "less", "clear":
	default:
		return "", invalid("unknown rating")
	}
	var date, headline, url, topic, section, sender string
	var item, src sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT e.date, a.headline, a.url, a.topic, a.item_id, a.source_id, sc.kind, a.source_name
		FROM articles a JOIN sections sc ON sc.id = a.section_id JOIN editions e ON e.id = sc.edition_id
		WHERE a.id = ? AND e.user_id = ?`, articleID, userID).Scan(&date, &headline, &url, &topic, &item, &src, &section, &sender)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if section != "mail" {
		sender = ""
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO feedback (user_id, article_id, item_id, source_id, url, headline, topic, kind, created_at, section, sender)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, articleID, item, src, url, headline, topic, kind, s.now(), section, sender)
	return date, err
}

// ActiveUserIDs lists every active user, for the nightly edition run.
func (s *Store) ActiveUserIDs(ctx context.Context) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM users WHERE is_active = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ArticleImage returns the picture address of an article in one of the
// user's editions ("" if it has none), or ErrNotFound.
func (s *Store) ArticleImage(ctx context.Context, userID string, articleID int64) (string, error) {
	var img string
	err := s.DB.QueryRowContext(ctx, `SELECT a.image FROM articles a JOIN sections sc ON sc.id = a.section_id
		JOIN editions e ON e.id = sc.edition_id WHERE a.id = ? AND e.user_id = ?`, articleID, userID).Scan(&img)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return img, err
}
