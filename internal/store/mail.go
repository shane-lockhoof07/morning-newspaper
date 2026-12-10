package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// What a reader tells the paper about their mail. It stays with mail: it's
// only ever put in the mail section's prompt, never the news or the learned
// note.

// MailNote is the reader's own words on which mail matters to them.
func (s *Store) MailNote(ctx context.Context, userID string) (string, error) {
	var note string
	err := s.DB.QueryRowContext(ctx, `SELECT mail_note FROM user_prefs WHERE user_id = ?`, userID).Scan(&note)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return note, err
}

// SaveMailNote stores it.
func (s *Store) SaveMailNote(ctx context.Context, userID, note string) error {
	note = strings.TrimSpace(note)
	if len(note) > 2000 {
		return invalid("Keep it under 2,000 characters.")
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO user_prefs (user_id, mail_note, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET mail_note = excluded.mail_note, updated_at = excluded.updated_at`,
		userID, note, s.now())
	return err
}

// MailRating is the reader's verdict on one email they were shown.
type MailRating struct {
	Sender, Subject string
	Up              bool
}

// MailRatings are the reader's latest verdicts on mail, newest first.
func (s *Store) MailRatings(ctx context.Context, userID string, limit int) ([]MailRating, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT sender, headline, kind FROM feedback f
		WHERE user_id = ? AND section = 'mail' AND id = (SELECT MAX(id) FROM feedback g
			WHERE g.user_id = f.user_id AND g.section = 'mail' AND g.headline = f.headline AND g.sender = f.sender)
		ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailRating
	for rows.Next() {
		var r MailRating
		var kind string
		if err := rows.Scan(&r.Sender, &r.Subject, &kind); err != nil {
			return nil, err
		}
		if kind == "clear" {
			continue
		}
		r.Up = kind == "up" || kind == "more"
		out = append(out, r)
	}
	return out, rows.Err()
}

// HiddenSender is someone whose mail the paper leaves out.
type HiddenSender struct {
	Address, Name string
	At            time.Time
}

// HiddenSenders lists them, by name.
func (s *Store) HiddenSenders(ctx context.Context, userID string) ([]HiddenSender, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT address, name, created_at FROM mail_hidden WHERE user_id = ?
		ORDER BY lower(CASE name WHEN '' THEN address ELSE name END)`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HiddenSender
	for rows.Next() {
		var h HiddenSender
		var at string
		if err := rows.Scan(&h.Address, &h.Name, &at); err != nil {
			return nil, err
		}
		h.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, h)
	}
	return out, rows.Err()
}

// HideSenderOf hides the sender of an email in one of the reader's papers,
// and takes that sender's mail out of the paper it's in. It returns the
// paper's date and the sender's name.
func (s *Store) HideSenderOf(ctx context.Context, userID string, articleID int64) (date, name string, err error) {
	var sectionID int64
	var address sql.NullString
	err = s.DB.QueryRowContext(ctx, `SELECT e.date, a.section_id, a.source_name, json_extract(i.data, '$.address')
		FROM articles a JOIN sections sc ON sc.id = a.section_id JOIN editions e ON e.id = sc.edition_id
		LEFT JOIN items i ON i.id = a.item_id
		WHERE a.id = ? AND e.user_id = ? AND sc.kind = 'mail'`, articleID, userID).Scan(&date, &sectionID, &name, &address)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	addr := strings.ToLower(strings.TrimSpace(address.String))
	if addr == "" {
		return "", "", invalid("This email's sender isn't known any more, so it can't be hidden.")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO mail_hidden (user_id, address, name, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, address) DO UPDATE SET name = excluded.name`, userID, addr, clip(name, 200), s.now()); err != nil {
		return "", "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM articles WHERE section_id = ? AND item_id IN
		(SELECT id FROM items WHERE lower(json_extract(data, '$.address')) = ?)`, sectionID, addr); err != nil {
		return "", "", err
	}
	return date, name, tx.Commit()
}

// ShowSender undoes HideSenderOf for future papers.
func (s *Store) ShowSender(ctx context.Context, userID, address string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM mail_hidden WHERE user_id = ? AND address = ?`, userID, strings.ToLower(address))
	return err
}
