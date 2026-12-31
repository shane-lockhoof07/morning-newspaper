package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const CookieName = "paper_session"

// Sessions are server-side: the cookie carries a random token, the database
// only its hash. They end after IdleTTL unused or AbsoluteTTL in total.
type Sessions struct {
	DB          *sql.DB
	IdleTTL     time.Duration
	AbsoluteTTL time.Duration
	Secure      bool   // the cookie's Secure flag; false only for plain-http local use
	Path        string // the cookie's path: the app's base path, so other apps on the host never see it
	Now         func() time.Time
}

func (s *Sessions) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Create starts a session and returns the token for the cookie.
func (s *Sessions) Create(ctx context.Context, userID, userAgent string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at, user_agent)
		VALUES (?, ?, ?, ?, ?, ?)`, hashToken(token), userID, ts(now), ts(now.Add(s.AbsoluteTTL)), ts(now), userAgent)
	return token, err
}

// Lookup returns the user id for a valid token, refreshing last_seen at most
// once a minute.
func (s *Sessions) Lookup(ctx context.Context, token string) (userID string, ok bool, err error) {
	if token == "" || len(token) > 100 {
		return "", false, nil
	}
	id := hashToken(token)
	var expires, lastSeen string
	err = s.DB.QueryRowContext(ctx, `SELECT s.user_id, s.expires_at, s.last_seen_at FROM sessions s
		JOIN users u ON u.id = s.user_id WHERE s.id = ? AND u.is_active = 1`, id).Scan(&userID, &expires, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	now := s.now()
	exp, _ := time.Parse(time.RFC3339Nano, expires)
	seen, _ := time.Parse(time.RFC3339Nano, lastSeen)
	if !now.Before(exp) || now.Sub(seen) > s.IdleTTL {
		s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
		return "", false, nil
	}
	if now.Sub(seen) > time.Minute {
		s.DB.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, ts(now), id)
	}
	return userID, true, nil
}

// Revoke ends one session.
func (s *Sessions) Revoke(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, hashToken(token))
	return err
}

// RevokeAll ends every session of a user except keepToken (if given).
func (s *Sessions) RevokeAll(ctx context.Context, userID, keepToken string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, hashToken(keepToken))
	return err
}

// SetCookie writes the session cookie.
func (s *Sessions) SetCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: s.cookiePath(), MaxAge: int(s.AbsoluteTTL.Seconds()),
		HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteLaxMode})
}

// ClearCookie removes it.
func (s *Sessions) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: s.cookiePath(), MaxAge: -1,
		HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteLaxMode})
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// ------------------------------------------------------------- limits --

// Window is an in-memory sliding-window counter per key. In memory is right
// for exactly one replica; it resets on restart, which only loosens a limit.
type Window struct {
	Limit int
	Span  time.Duration
	Now   func() time.Time
	mu    sync.Mutex
	hits  map[string][]time.Time
}

func (w *Window) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Window) prune(key string, now time.Time) []time.Time {
	hs := w.hits[key]
	i := 0
	for i < len(hs) && now.Sub(hs[i]) > w.Span {
		i++
	}
	hs = hs[i:]
	if len(hs) == 0 {
		delete(w.hits, key)
	} else {
		w.hits[key] = hs
	}
	return hs
}

// RetryAfter is 0 when key is under its limit, else seconds to wait.
func (w *Window) RetryAfter(key string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hits == nil {
		w.hits = map[string][]time.Time{}
	}
	now := w.now()
	hs := w.prune(key, now)
	if len(hs) < w.Limit {
		return 0
	}
	return int(w.Span-now.Sub(hs[0]))/int(time.Second) + 1
}

// Hit records one event for key.
func (w *Window) Hit(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hits == nil {
		w.hits = map[string][]time.Time{}
	}
	w.hits[key] = append(w.prune(key, w.now()), w.now())
}

// Take records one event for key if that keeps it within its limit, and
// says whether it did. Counting an attempt before its outcome is known keeps
// attempts made at the same moment within the limit too.
func (w *Window) Take(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hits == nil {
		w.hits = map[string][]time.Time{}
	}
	now := w.now()
	hs := w.prune(key, now)
	if len(hs) >= w.Limit {
		return false
	}
	w.hits[key] = append(hs, now)
	return true
}

// Undo takes back key's latest event: it turned out not to count.
func (w *Window) Undo(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if hs := w.hits[key]; len(hs) > 1 {
		w.hits[key] = hs[:len(hs)-1]
	} else {
		delete(w.hits, key)
	}
}

// Reset clears key (a successful login clears its username's failures).
func (w *Window) Reset(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.hits, key)
}

// ------------------------------------------------------------ client IP --

// ClientIP is the address `hops` trusted proxies back: each proxy appends
// one X-Forwarded-For entry, so the client is that many entries from the
// end. With hops = 0 (or too few entries) it is the TCP peer. A client can
// prepend whatever it likes to the header; it can't change the entries our
// own proxies appended.
func ClientIP(r *http.Request, hops int) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if hops <= 0 {
		return peer
	}
	var parts []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		for _, p := range strings.Split(h, ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
	}
	if len(parts) < hops {
		return peer
	}
	ip := parts[len(parts)-hops]
	if net.ParseIP(ip) == nil {
		return peer
	}
	return ip
}

func (s *Sessions) cookiePath() string {
	if s.Path == "" {
		return "/"
	}
	return s.Path
}
