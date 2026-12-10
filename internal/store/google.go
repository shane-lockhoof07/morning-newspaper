package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"ai-newspaper/internal/crypto"
)

// GoogleApp is the server's Google sign-in, set up once by an admin. The
// client secret is sealed; SecretLast4 is all the UI shows of it.
type GoogleApp struct {
	ClientID    string
	SecretLast4 string
	secret      string // sealed
}

// Configured reports whether readers can connect Google.
func (g GoogleApp) Configured() bool { return g.ClientID != "" && g.secret != "" }

func (s *Store) GoogleApp(ctx context.Context) (*GoogleApp, error) {
	raw, err := s.setting(ctx, "google")
	if err != nil {
		return nil, err
	}
	var m map[string]string
	json.Unmarshal([]byte(raw), &m)
	return &GoogleApp{ClientID: m["client_id"], SecretLast4: m["secret_last4"], secret: m["secret_sealed"]}, nil
}

// GoogleSecret decrypts the client secret.
func (s *Store) GoogleSecret(ctx context.Context) (string, error) {
	g, err := s.GoogleApp(ctx)
	if err != nil || g.secret == "" {
		return "", err
	}
	return s.Keys.Open("settings:google:secret", g.secret)
}

// SaveGoogleApp stores the sign-in. An empty newSecret keeps the saved one.
// An empty client ID with clear removes the whole setup.
func (s *Store) SaveGoogleApp(ctx context.Context, clientID, newSecret string, clear bool) error {
	cur, err := s.GoogleApp(ctx)
	if err != nil {
		return err
	}
	m := map[string]string{}
	if !clear {
		clientID = strings.TrimSpace(clientID)
		if clientID == "" || len(clientID) > 300 || strings.ContainsAny(clientID, " /\t\n") {
			return invalid("paste the Client ID from Google: it ends in .apps.googleusercontent.com")
		}
		if !strings.HasSuffix(clientID, ".apps.googleusercontent.com") {
			return invalid("that isn't a Google Client ID: it should end in .apps.googleusercontent.com")
		}
		m["client_id"], m["secret_sealed"], m["secret_last4"] = clientID, cur.secret, cur.SecretLast4
		if sec := strings.TrimSpace(newSecret); sec != "" {
			if len(sec) > 300 || strings.ContainsAny(sec, " \t\n") {
				return invalid("that doesn't look like a client secret")
			}
			sealed, err := s.Keys.Seal("settings:google:secret", sec)
			if err != nil {
				return invalid("%v", err)
			}
			m["secret_sealed"], m["secret_last4"] = sealed, crypto.Last4(sec)
		}
		if m["secret_sealed"] == "" {
			return invalid("paste the Client secret too")
		}
	}
	b, _ := json.Marshal(m)
	return s.putSetting(ctx, "google", string(b))
}

// GoogleAccount is a reader's connection.
type GoogleAccount struct {
	Email       string
	Scopes      []string
	Status      string // ok, broken
	Error       string
	ConnectedAt string
}

// Has reports whether a scope was granted.
func (g GoogleAccount) Has(scope string) bool {
	for _, s := range g.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// GoogleAccount returns the reader's connection, or nil if there is none.
func (s *Store) GoogleAccount(ctx context.Context, userID string) (*GoogleAccount, error) {
	g := &GoogleAccount{}
	var scopes string
	err := s.DB.QueryRowContext(ctx, `SELECT email, scopes, status, error, connected_at FROM google_accounts WHERE user_id = ?`,
		userID).Scan(&g.Email, &scopes, &g.Status, &g.Error, &g.ConnectedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	g.Scopes = strings.Fields(scopes)
	return g, err
}

func googleContext(userID string) string { return "google:refresh:" + userID }

// SaveGoogleAccount stores a new connection, replacing an old one.
func (s *Store) SaveGoogleAccount(ctx context.Context, userID, email string, scopes []string, refresh string) error {
	if refresh == "" {
		return errors.New("google returned no refresh token")
	}
	sealed, err := s.Keys.Seal(googleContext(userID), refresh)
	if err != nil {
		return invalid("%v", err)
	}
	now := s.now()
	_, err = s.DB.ExecContext(ctx, `INSERT INTO google_accounts (user_id, email, scopes, refresh_sealed, status, error, connected_at, updated_at)
		VALUES (?, ?, ?, ?, 'ok', '', ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET email = excluded.email, scopes = excluded.scopes, refresh_sealed = excluded.refresh_sealed,
		status = 'ok', error = '', connected_at = excluded.connected_at, updated_at = excluded.updated_at`,
		userID, clip(email, 320), strings.Join(scopes, " "), sealed, now, now)
	return err
}

// GoogleRefreshToken decrypts the reader's refresh token ("" if none).
func (s *Store) GoogleRefreshToken(ctx context.Context, userID string) (string, error) {
	var sealed string
	err := s.DB.QueryRowContext(ctx, `SELECT refresh_sealed FROM google_accounts WHERE user_id = ?`, userID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.Keys.Open(googleContext(userID), sealed)
}

// MarkGoogle records whether the connection still works. msg is shown to
// the reader.
func (s *Store) MarkGoogle(ctx context.Context, userID string, ok bool, msg string) error {
	status := "ok"
	if !ok {
		status = "broken"
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE google_accounts SET status = ?, error = ?, updated_at = ? WHERE user_id = ?`,
		status, clip(msg, 500), s.now(), userID)
	return err
}

// DeleteGoogleAccount forgets the connection and the Calendar and Gmail
// sources with everything they collected.
func (s *Store) DeleteGoogleAccount(ctx context.Context, userID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM google_accounts WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE user_id = ? AND kind IN ('google_calendar', 'gmail')`, userID); err != nil {
		return err
	}
	// Everything kept about their mail goes too: ratings (which hold
	// subjects and senders) and hidden senders.
	for _, q := range []string{`DELETE FROM feedback WHERE user_id = ? AND section = 'mail'`, `DELETE FROM mail_hidden WHERE user_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EnsureGoogleSources adds the Calendar and Gmail sources for the scopes
// granted (once each), and removes the one whose scope was not granted.
func (s *Store) EnsureGoogleSources(ctx context.Context, userID string, calendar, gmail bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, k := range []struct {
		kind, name, config string
		want               bool
	}{
		{"google_calendar", "Calendar", `{"days":"2"}`, calendar},
		{"gmail", "Gmail", `{}`, gmail},
	} {
		if !k.want {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE user_id = ? AND kind = ?`, userID, k.kind); err != nil {
				return err
			}
			continue
		}
		var n int
		tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sources WHERE user_id = ? AND kind = ?`, userID, k.kind).Scan(&n)
		if n > 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sources (user_id, kind, name, config, privacy, created_at)
			VALUES (?, ?, ?, ?, 'private', ?)`, userID, k.kind, k.name, k.config, s.now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
