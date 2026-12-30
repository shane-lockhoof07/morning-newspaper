package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// InviteLife is how long an invitation stays usable.
const InviteLife = 7 * 24 * time.Hour

// Invite is an admin's invitation for one person to make an account (see
// migration 0012). Its secret is shown once, when it is made.
type Invite struct {
	ID        string
	Name      string // who it's for; fills in their name
	CreatedAt time.Time
	ExpiresAt time.Time
}

func (s *Store) clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func hashInviteToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

// CreateInvite makes an invitation for name and returns its secret.
func (s *Store) CreateInvite(ctx context.Context, createdBy, name string) (string, error) {
	name = strings.TrimSpace(name)
	if len(name) > 100 {
		return "", invalid("the name must be at most 100 characters")
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.clock().UTC()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO invites (id, token_hash, name, created_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, newID(), hashInviteToken(token), name, createdBy,
		now.Format(time.RFC3339Nano), now.Add(InviteLife).Format(time.RFC3339Nano))
	return token, err
}

func scanInvite(sc interface{ Scan(...any) error }) (*Invite, error) {
	var in Invite
	var created, expires string
	if err := sc.Scan(&in.ID, &in.Name, &created, &expires); err != nil {
		return nil, err
	}
	in.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	in.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expires)
	return &in, nil
}

// PendingInvites lists the invitations nobody has used yet that haven't
// expired, newest first.
func (s *Store) PendingInvites(ctx context.Context) ([]Invite, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, created_at, expires_at FROM invites
		WHERE used_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.clock()
	var out []Invite
	for rows.Next() {
		in, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		if now.Before(in.ExpiresAt) {
			out = append(out, *in)
		}
	}
	return out, rows.Err()
}

// DeleteInvite withdraws an invitation; its link stops working.
func (s *Store) DeleteInvite(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM invites WHERE id = ? AND used_at IS NULL`, id)
	return err
}

// InviteByToken returns the usable invitation with this secret, or
// ErrNotFound if there is none, it was used, or it expired.
func (s *Store) InviteByToken(ctx context.Context, token string) (*Invite, error) {
	return s.inviteByToken(ctx, s.DB, token)
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) inviteByToken(ctx context.Context, q queryRower, token string) (*Invite, error) {
	if token == "" || len(token) > 100 {
		return nil, ErrNotFound
	}
	in, err := scanInvite(q.QueryRowContext(ctx, `SELECT id, name, created_at, expires_at FROM invites
		WHERE token_hash = ? AND used_at IS NULL`, hashInviteToken(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !s.clock().Before(in.ExpiresAt) {
		return nil, ErrNotFound
	}
	return in, nil
}

// AcceptInvite makes the invited person's account, never an admin, and
// uses up the invitation. It returns ErrNotFound if the invitation can't be
// used, and ErrInvalid for a problem with what they chose.
func (s *Store) AcceptInvite(ctx context.Context, token, username, displayName, password string) (string, error) {
	if _, err := s.InviteByToken(ctx, token); err != nil {
		return "", err
	}
	a, err := newAccount(ctx, username, displayName, password)
	if err != nil {
		return "", err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	in, err := s.inviteByToken(ctx, tx, token)
	if err != nil {
		return "", err
	}
	// The first write takes SQLite's lock, so a second use of the same link
	// waits here and then finds it used.
	res, err := tx.ExecContext(ctx, `UPDATE invites SET used_at = ? WHERE id = ? AND used_at IS NULL`, s.now(), in.ID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrNotFound
	}
	id, err := s.createUser(ctx, tx, a, false)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE invites SET used_by = ? WHERE id = ?`, id, in.ID); err != nil {
		return "", err
	}
	return id, tx.Commit()
}
