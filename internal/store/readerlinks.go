package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// ReaderLink is a reader's private link for an e-reader (see migration
// 0009). The secret itself is shown once, when it is made.
type ReaderLink struct {
	CreatedAt time.Time
	LastUsed  time.Time // zero if never opened
}

// readerAlphabet has no letters that read alike on a small screen (l/1,
// o/0), so the secret can be typed on an e-reader's keyboard.
const readerAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"

// readerTokenLen characters of 32 make 100 random bits.
const readerTokenLen = 20

// normalReaderToken drops the dashes the secret is shown with and any
// capitals an e-reader's keyboard added.
func normalReaderToken(token string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(token), "-", ""))
}

func hashReaderToken(token string) string {
	sum := sha256.Sum256([]byte(normalReaderToken(token)))
	return hex.EncodeToString(sum[:])
}

// NewReaderLink makes the user a new link, replacing any old one, and
// returns its secret in groups of four, e.g. "k3j9-x8p2-…".
func (s *Store) NewReaderLink(ctx context.Context, userID string) (string, error) {
	raw := make([]byte, readerTokenLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	for i, c := range raw {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(readerAlphabet[int(c)%len(readerAlphabet)]) // 256 is a multiple of 32: no bias
	}
	token := b.String()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO reader_links (user_id, token_hash, created_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET token_hash = excluded.token_hash, created_at = excluded.created_at, last_used_at = NULL`,
		userID, hashReaderToken(token), s.now())
	return token, err
}

// ReaderLinkFor returns the user's link, or nil if they have none.
func (s *Store) ReaderLinkFor(ctx context.Context, userID string) (*ReaderLink, error) {
	var created string
	var used sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT created_at, last_used_at FROM reader_links WHERE user_id = ?`, userID).Scan(&created, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l := &ReaderLink{}
	l.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if used.Valid {
		l.LastUsed, _ = time.Parse(time.RFC3339Nano, used.String)
	}
	return l, nil
}

// DeleteReaderLink turns the user's link off.
func (s *Store) DeleteReaderLink(ctx context.Context, userID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM reader_links WHERE user_id = ?`, userID)
	return err
}

// UserByReaderToken returns the active user whose link has this secret, or
// ErrNotFound, and notes that the link was used.
func (s *Store) UserByReaderToken(ctx context.Context, token string) (*User, error) {
	if n := len(normalReaderToken(token)); n != readerTokenLen {
		return nil, ErrNotFound
	}
	h := hashReaderToken(token)
	var userID string
	err := s.DB.QueryRowContext(ctx, `SELECT user_id FROM reader_links WHERE token_hash = ?`, h).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE reader_links SET last_used_at = ? WHERE token_hash = ?`, s.now(), h)
	return u, err
}
