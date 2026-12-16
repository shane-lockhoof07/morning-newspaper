package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// PictureKinds are the pictures a reader can set (see migration 0010).
var PictureKinds = []string{"masthead", "cover"}

func knownPicture(kind string) bool {
	for _, k := range PictureKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// SavePicture stores a reader's picture (a JPEG the caller made), replacing
// the old one.
func (s *Store) SavePicture(ctx context.Context, userID, kind string, jpeg []byte) error {
	if !knownPicture(kind) {
		return invalid("unknown picture %q", kind)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO pictures (user_id, kind, data, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, kind) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at`,
		userID, kind, jpeg, s.now())
	return err
}

// Picture returns a reader's picture and when it was set, or ErrNotFound.
func (s *Store) Picture(ctx context.Context, userID, kind string) ([]byte, time.Time, error) {
	var data []byte
	var updated string
	err := s.DB.QueryRowContext(ctx, `SELECT data, updated_at FROM pictures WHERE user_id = ? AND kind = ?`, userID, kind).
		Scan(&data, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, ErrNotFound
	}
	t, _ := time.Parse(time.RFC3339Nano, updated)
	return data, t, err
}

// PictureTimes returns when each of the reader's pictures was set, by kind;
// a kind they haven't set is missing.
func (s *Store) PictureTimes(ctx context.Context, userID string) (map[string]time.Time, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, updated_at FROM pictures WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var kind, updated string
		if err := rows.Scan(&kind, &updated); err != nil {
			return nil, err
		}
		out[kind], _ = time.Parse(time.RFC3339Nano, updated)
	}
	return out, rows.Err()
}

// DeletePicture removes a reader's picture.
func (s *Store) DeletePicture(ctx context.Context, userID, kind string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM pictures WHERE user_id = ? AND kind = ?`, userID, kind)
	return err
}
