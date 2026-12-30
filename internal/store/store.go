// Package store is the app's data access. Every per-user query takes the user
// id and filters on it, so one user can never read or change another's rows.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/crypto"
)

var (
	ErrNotFound = errors.New("not found")
	ErrInvalid  = errors.New("invalid input")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

type Store struct {
	DB   *sql.DB
	Keys *crypto.Keyring
	Now  func() time.Time
}

func (s *Store) now() string {
	if s.Now != nil {
		return s.Now().UTC().Format(time.RFC3339Nano)
	}
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func newID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------------------------------------------------------- users --

type User struct {
	ID          string
	Username    string
	DisplayName string
	IsAdmin     bool
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser adds a user with default preferences. The first user created on
// an empty server is always an admin.
func (s *Store) CreateUser(ctx context.Context, username, displayName, password string, admin bool) (string, error) {
	a, err := newAccount(ctx, username, displayName, password)
	if err != nil {
		return "", err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := s.createUser(ctx, tx, a, admin)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// account is a user to be added, checked and with the password hashed.
type account struct{ username, displayName, hash string }

// newAccount checks what a new user chose and hashes the password. Do it
// before a transaction: it may wait its turn, and nobody can write meanwhile.
func newAccount(ctx context.Context, username, displayName, password string) (*account, error) {
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	if username == "" || len(username) > 64 || strings.ContainsAny(username, " \t\r\n") {
		return nil, invalid("username must be 1 to 64 characters with no spaces")
	}
	if displayName == "" {
		displayName = username
	}
	if len(displayName) > 100 {
		return nil, invalid("display name must be at most 100 characters")
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return nil, err
	}
	return &account{username, displayName, hash}, nil
}

// hashPassword is auth.Hash with a weak password as the user's to fix.
func hashPassword(ctx context.Context, password string) (string, error) {
	hash, err := auth.Hash(ctx, password)
	if errors.Is(err, auth.ErrWeakPassword) {
		return "", invalid("%v", err)
	}
	return hash, err
}

// createUser is the part of CreateUser inside a transaction.
func (s *Store) createUser(ctx context.Context, tx *sql.Tx, a *account, admin bool) (string, error) {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		admin = true
	}
	id := newID()
	now := s.now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, display_name, password_hash, is_admin, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id, a.username, a.displayName, a.hash, b2i(admin), now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return "", invalid("that username is taken")
		}
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_prefs (user_id, updated_at) VALUES (?, ?)`, id, now); err != nil {
		return "", err
	}
	return id, nil
}

// Authenticate checks a username and password. Unknown users cost the same
// time as a wrong password. The error is auth.ErrBusy when too many others
// are being checked.
func (s *Store) Authenticate(ctx context.Context, username, password string) (string, bool, error) {
	var id, hash string
	err := s.DB.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE username = ? AND is_active = 1`,
		strings.TrimSpace(username)).Scan(&id, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	ok, err := auth.Verify(ctx, hash, password)
	if err != nil || !ok {
		return "", false, err
	}
	return id, true, nil
}

func (s *Store) UserByID(ctx context.Context, id string) (*User, error) {
	u := &User{}
	var admin int
	err := s.DB.QueryRowContext(ctx, `SELECT id, username, display_name, is_admin FROM users WHERE id = ? AND is_active = 1`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &admin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.IsAdmin = admin == 1
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, username, display_name, is_admin FROM users WHERE is_active = 1 ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var admin int
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &admin); err != nil {
			return nil, err
		}
		u.IsAdmin = admin == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) ChangePassword(ctx context.Context, userID, current, next string) error {
	var hash string
	if err := s.DB.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&hash); err != nil {
		return err
	}
	if ok, err := auth.Verify(ctx, hash, current); err != nil {
		return err
	} else if !ok {
		return invalid("the current password is wrong")
	}
	nh, err := hashPassword(ctx, next)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, nh, userID)
	return err
}

// ---------------------------------------------------------- preferences --

type Prefs struct {
	Profile     string
	LearnedNote string
	CloudMode   string // off, public, all
	Timezone    string
	Style       string // how the front page should read, in their words
	Calm        bool   // leave out outrage, gossip and doom unless it matters to the reader
}

func (s *Store) Prefs(ctx context.Context, userID string) (*Prefs, error) {
	p := &Prefs{}
	err := s.DB.QueryRowContext(ctx, `SELECT profile, learned_note, cloud_mode, timezone, calm, front_page_style FROM user_prefs WHERE user_id = ?`, userID).
		Scan(&p.Profile, &p.LearnedNote, &p.CloudMode, &p.Timezone, &p.Calm, &p.Style)
	if errors.Is(err, sql.ErrNoRows) {
		return &Prefs{CloudMode: "off", Timezone: "UTC", Calm: true}, nil
	}
	return p, err
}

func (s *Store) SavePrefs(ctx context.Context, userID string, p Prefs) error {
	if len(p.Profile) > 4000 || len(p.LearnedNote) > 4000 {
		return invalid("keep the profile and the learned note under 4000 characters each")
	}
	if len(p.Style) > 1000 {
		return invalid("keep how the front page should read under 1000 characters")
	}
	switch p.CloudMode {
	case "off", "public", "all":
	default:
		return invalid("unknown cloud mode")
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil || p.Timezone == "" || p.Timezone == "Local" {
		return invalid("unknown time zone %q (use a name like America/Denver)", p.Timezone)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO user_prefs (user_id, profile, learned_note, cloud_mode, timezone, calm, front_page_style, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET profile = excluded.profile, learned_note = excluded.learned_note,
		cloud_mode = excluded.cloud_mode, timezone = excluded.timezone, calm = excluded.calm,
		front_page_style = excluded.front_page_style, updated_at = excluded.updated_at`,
		userID, strings.TrimSpace(p.Profile), strings.TrimSpace(p.LearnedNote), p.CloudMode, p.Timezone, b2i(p.Calm),
		strings.TrimSpace(p.Style), s.now())
	return err
}

// --------------------------------------------------------------- topics --

type Topic struct {
	ID     int64
	Name   string
	Weight float64
}

func (s *Store) Topics(ctx context.Context, userID string) ([]Topic, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, weight FROM topics WHERE user_id = ? ORDER BY weight DESC, name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Topic
	for rows.Next() {
		var t Topic
		if err := rows.Scan(&t.ID, &t.Name, &t.Weight); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func checkWeight(w float64) error {
	if w < 0 || w > 3 {
		return invalid("weight must be between 0 and 3")
	}
	return nil
}

func (s *Store) AddTopic(ctx context.Context, userID, name string, weight float64) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return invalid("a topic name is 1 to 60 characters")
	}
	if err := checkWeight(weight); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO topics (user_id, name, weight) VALUES (?, ?, ?)
		ON CONFLICT(user_id, name) DO UPDATE SET weight = excluded.weight`, userID, name, weight)
	return err
}

// EnsureTopic adds a topic unless the user already has one by that name,
// whose weight is then left alone.
func (s *Store) EnsureTopic(ctx context.Context, userID, name string, weight float64) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 60 {
		return invalid("a topic name is 1 to 60 characters")
	}
	if err := checkWeight(weight); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO topics (user_id, name, weight) VALUES (?, ?, ?)
		ON CONFLICT(user_id, name) DO NOTHING`, userID, name, weight)
	return err
}

func (s *Store) SetTopicWeight(ctx context.Context, userID string, id int64, weight float64) error {
	if err := checkWeight(weight); err != nil {
		return err
	}
	return affected(s.DB.ExecContext(ctx, `UPDATE topics SET weight = ? WHERE id = ? AND user_id = ?`, weight, id, userID))
}

func (s *Store) DeleteTopic(ctx context.Context, userID string, id int64) error {
	return affected(s.DB.ExecContext(ctx, `DELETE FROM topics WHERE id = ? AND user_id = ?`, id, userID))
}

// -------------------------------------------------------------- sources --

// Kind describes a source type: its default privacy class and whether it
// is a news source. Private kinds can never be made public.
type Kind struct {
	Name    string
	Label   string
	Private bool
}

var Kinds = map[string]Kind{
	"weather":         {"weather", "Weather", false},
	"rss":             {"rss", "News feed", false},
	"search":          {"search", "Interest", false},
	"workout":         {"workout", "Workout Tracker", true},
	"google_calendar": {"google_calendar", "Google Calendar", true},
	"gmail":           {"gmail", "Gmail", true},
}

type Source struct {
	ID         int64
	Kind       string
	Name       string
	Config     map[string]string
	Privacy    string
	Enabled    bool
	LastRunAt  string
	LastStatus string
	LastError  string
	ItemCount  int
	LatestItem string
	UserID     string
}

func (s Source) KindLabel() string { return Kinds[s.Kind].Label }

// Sealed config values are stored under keys ending in "_sealed"; the UI
// only ever sees whether one is set.
func (s Source) HasSecret(key string) bool { return s.Config[key+"_sealed"] != "" }

func (s *Store) Sources(ctx context.Context, userID string) ([]Source, error) {
	return s.querySources(ctx, `WHERE user_id = ? ORDER BY kind, name`, userID)
}

const sourceCols = `SELECT id, kind, name, config, privacy, enabled,
	COALESCE(last_run_at, ''), COALESCE(last_status, ''), last_error,
	(SELECT COUNT(*) FROM items i WHERE i.source_id = sources.id),
	COALESCE((SELECT title FROM items i WHERE i.source_id = sources.id
		ORDER BY COALESCE(i.published_at, i.fetched_at) DESC, i.id DESC LIMIT 1), ''),
	user_id
	FROM sources `

func (s *Store) querySources(ctx context.Context, where string, args ...any) ([]Source, error) {
	rows, err := s.DB.QueryContext(ctx, sourceCols+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		var src Source
		var cfg string
		var en int
		if err := rows.Scan(&src.ID, &src.Kind, &src.Name, &cfg, &src.Privacy, &en,
			&src.LastRunAt, &src.LastStatus, &src.LastError, &src.ItemCount, &src.LatestItem, &src.UserID); err != nil {
			return nil, err
		}
		src.Enabled = en == 1
		json.Unmarshal([]byte(cfg), &src.Config)
		out = append(out, src)
	}
	return out, rows.Err()
}

// SourceInput is what the settings form submits. Secrets are sealed before
// they are stored and never returned.
type SourceInput struct {
	Kind    string
	Name    string
	Config  map[string]string
	Secrets map[string]string
}

func checkURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", invalid("enter a web address starting with http:// or https://")
	}
	return u.String(), nil
}

func (s *Store) validateSource(in *SourceInput) error {
	k, ok := Kinds[in.Kind]
	if !ok {
		return invalid("unknown source type")
	}
	in.Name = strings.TrimSpace(in.Name)
	named := in.Name != ""
	if !named {
		in.Name = k.Label
	}
	if len([]rune(in.Name)) > 100 {
		return invalid("a name is at most 100 characters")
	}
	cfg := map[string]string{}
	get := func(key string) string { return strings.TrimSpace(in.Config[key]) }
	switch in.Kind {
	case "rss":
		u, err := checkURL(get("url"))
		if err != nil {
			return err
		}
		cfg["url"] = u
		if t := get("topic"); len([]rune(t)) <= 60 {
			cfg["topic"] = t
		}
	case "search":
		// An interest: the name is also its topic, so it gets a section and a
		// More/Less weight like any topic.
		site := get("site") // a site without a feed, followed through the search
		if site == "" && (!named || len([]rune(in.Name)) > 60) {
			return invalid("give the interest a short name, e.g. Archaeology (at most 60 characters)")
		}
		q := get("query")
		if q == "" {
			q = in.Name
		}
		if len([]rune(q)) > 200 {
			return invalid("search words are at most 200 characters")
		}
		d := get("description")
		if len([]rune(d)) > 1000 {
			return invalid("a description is at most 1000 characters")
		}
		region := get("region")
		if _, ok := SearchRegions[region]; !ok {
			region = "US"
		}
		cfg["query"], cfg["description"], cfg["region"], cfg["topic"] = q, d, region, in.Name
		if get("reach") == ReachWeek {
			cfg["reach"] = ReachWeek
		}
		if site != "" {
			if strings.ContainsAny(site, " /:") || len(site) > 200 {
				return invalid("bad site name")
			}
			cfg["site"], cfg["topic"] = site, "" // it looks as far back as its section's interest
			delete(cfg, "reach")
			if t := get("topic"); len([]rune(t)) <= 60 {
				cfg["topic"] = t
			}
		}
	case "weather":
		lat, lon := get("latitude"), get("longitude")
		var la, lo float64
		if _, err := fmt.Sscanf(lat, "%g", &la); err != nil || la < -90 || la > 90 {
			return invalid("latitude must be a number between -90 and 90")
		}
		if _, err := fmt.Sscanf(lon, "%g", &lo); err != nil || lo < -180 || lo > 180 {
			return invalid("longitude must be a number between -180 and 180")
		}
		cfg["latitude"], cfg["longitude"] = fmt.Sprint(la), fmt.Sprint(lo)
		cfg["units"] = "metric"
		if get("units") == "imperial" {
			cfg["units"] = "imperial"
		}
	case "workout":
		u, err := checkURL(get("url"))
		if err != nil {
			return err
		}
		cfg["url"] = strings.TrimRight(u, "/")
	case "google_calendar", "gmail":
		return invalid("Google sources are added from the Google tab once Google is connected")
	}
	in.Config = cfg
	return nil
}

// SearchRegions are the news-search editions offered for interests: which
// country's and language's coverage a search draws on.
var SearchRegions = map[string]string{
	"US": "United States", "GB": "United Kingdom", "CA": "Canada", "AU": "Australia", "IE": "Ireland",
	"IN": "India", "NZ": "New Zealand", "ZA": "South Africa",
}

func (s *Store) AddSource(ctx context.Context, userID string, in SourceInput) (int64, error) {
	if err := s.validateSource(&in); err != nil {
		return 0, err
	}
	privacy := "public"
	if Kinds[in.Kind].Private {
		privacy = "private"
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO sources (user_id, kind, name, config, privacy, created_at)
		VALUES (?, ?, ?, '{}', ?, ?)`, userID, in.Kind, in.Name, privacy, s.now())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	// Secrets are sealed with the row id in their context, so a sealed value
	// copied into another source does not decrypt.
	for k, v := range in.Secrets {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		sealed, err := s.Keys.Seal(secretContext(id, k), v)
		if err != nil {
			return 0, invalid("%v", err)
		}
		in.Config[k+"_sealed"] = sealed
	}
	b, _ := json.Marshal(in.Config)
	if _, err := tx.ExecContext(ctx, `UPDATE sources SET config = ? WHERE id = ?`, string(b), id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func secretContext(sourceID int64, key string) string {
	return fmt.Sprintf("source:%d:%s", sourceID, key)
}

// SourceSecret decrypts one secret of a source the user owns.
func (s *Store) SourceSecret(ctx context.Context, userID string, sourceID int64, key string) (string, error) {
	var cfg string
	err := s.DB.QueryRowContext(ctx, `SELECT config FROM sources WHERE id = ? AND user_id = ?`, sourceID, userID).Scan(&cfg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	m := map[string]string{}
	json.Unmarshal([]byte(cfg), &m)
	if m[key+"_sealed"] == "" {
		return "", nil
	}
	return s.Keys.Open(secretContext(sourceID, key), m[key+"_sealed"])
}

func (s *Store) SetSourceEnabled(ctx context.Context, userID string, id int64, on bool) error {
	return affected(s.DB.ExecContext(ctx, `UPDATE sources SET enabled = ? WHERE id = ? AND user_id = ?`, b2i(on), id, userID))
}

func (s *Store) DeleteSource(ctx context.Context, userID string, id int64) error {
	return affected(s.DB.ExecContext(ctx, `DELETE FROM sources WHERE id = ? AND user_id = ?`, id, userID))
}

// ------------------------------------------------------------- settings --

// AISettings are server-wide and set by an admin. The cloud API key is
// sealed; CloudKeyLast4 is all the UI shows of it.
type AISettings struct {
	LocalURL      string // Ollama's address, e.g. http://192.168.1.50:11434
	LocalModel    string
	EmbedModel    string
	CloudProvider string // "" (none) or "anthropic"
	CloudModel    string
	CloudKeyLast4 string
	cloudKey      string // sealed
}

func (a AISettings) CloudConfigured() bool { return a.CloudProvider != "" && a.cloudKey != "" }

func (s *Store) setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) AISettings(ctx context.Context) (*AISettings, error) {
	raw, err := s.setting(ctx, "ai")
	if err != nil {
		return nil, err
	}
	var m map[string]string
	json.Unmarshal([]byte(raw), &m)
	return &AISettings{LocalURL: m["local_url"], LocalModel: m["local_model"], EmbedModel: m["embed_model"],
		CloudProvider: m["cloud_provider"], CloudModel: m["cloud_model"], CloudKeyLast4: m["cloud_key_last4"],
		cloudKey: m["cloud_key_sealed"]}, nil
}

// CloudKey decrypts the cloud API key.
func (s *Store) CloudKey(ctx context.Context) (string, error) {
	a, err := s.AISettings(ctx)
	if err != nil || a.cloudKey == "" {
		return "", err
	}
	return s.Keys.Open("settings:ai:cloud_key", a.cloudKey)
}

// SaveAISettings stores the AI settings. An empty newCloudKey keeps the
// saved key; clearCloudKey removes it.
func (s *Store) SaveAISettings(ctx context.Context, in AISettings, newCloudKey string, clearCloudKey bool) error {
	cur, err := s.AISettings(ctx)
	if err != nil {
		return err
	}
	m := map[string]string{}
	if v := strings.TrimSpace(in.LocalURL); v != "" {
		u, err := checkURL(v)
		if err != nil {
			return err
		}
		m["local_url"] = strings.TrimRight(u, "/")
	}
	for k, v := range map[string]string{"local_model": in.LocalModel, "embed_model": in.EmbedModel, "cloud_model": in.CloudModel} {
		if v = strings.TrimSpace(v); len(v) > 200 {
			return invalid("model names are at most 200 characters")
		} else {
			m[k] = v
		}
	}
	switch in.CloudProvider {
	case "", "anthropic":
		m["cloud_provider"] = in.CloudProvider
	default:
		return invalid("unknown cloud provider")
	}
	m["cloud_key_sealed"], m["cloud_key_last4"] = cur.cloudKey, cur.CloudKeyLast4
	if clearCloudKey {
		m["cloud_key_sealed"], m["cloud_key_last4"] = "", ""
	}
	if k := strings.TrimSpace(newCloudKey); k != "" {
		sealed, err := s.Keys.Seal("settings:ai:cloud_key", k)
		if err != nil {
			return invalid("%v", err)
		}
		m["cloud_key_sealed"], m["cloud_key_last4"] = sealed, crypto.Last4(k)
	}
	b, _ := json.Marshal(m)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ('ai', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, string(b), s.now())
	return err
}

// --------------------------------------------------------------- helpers --

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ------------------------------------------------------------- schedule --

// Schedule is when the server makes everyone's paper. It's server-wide and
// set by an admin: gather the news, then write it with AI, waiting up to
// WaitMinutes for the AI computer to wake.
type Schedule struct {
	Enabled     bool
	Time        string // "HH:MM"
	Timezone    string
	WaitMinutes int
}

// Location is the schedule's time zone.
func (sc Schedule) Location() *time.Location {
	if loc, err := time.LoadLocation(sc.Timezone); err == nil {
		return loc
	}
	return time.UTC
}

// DefaultSchedule makes papers at 05:00, waiting up to an hour for the AI.
// DefaultSchedule is used until an admin saves one: early morning in the
// server's own time zone (TZ), or UTC without one.
var DefaultSchedule = Schedule{Enabled: true, Time: "05:00", Timezone: serverZone(), WaitMinutes: 60}

func serverZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	return "UTC"
}

func (s *Store) Schedule(ctx context.Context) (Schedule, error) {
	raw, err := s.setting(ctx, "schedule")
	if err != nil || raw == "" {
		return DefaultSchedule, err
	}
	sc := DefaultSchedule
	var m struct {
		Enabled     *bool  `json:"enabled"`
		Time        string `json:"time"`
		Timezone    string `json:"timezone"`
		WaitMinutes int    `json:"wait_minutes"`
	}
	if json.Unmarshal([]byte(raw), &m) == nil {
		if m.Enabled != nil {
			sc.Enabled = *m.Enabled
		}
		if m.Time != "" {
			sc.Time = m.Time
		}
		if m.Timezone != "" {
			sc.Timezone = m.Timezone
		}
		sc.WaitMinutes = m.WaitMinutes
	}
	return sc, nil
}

func (s *Store) SaveSchedule(ctx context.Context, sc Schedule) error {
	if _, err := time.Parse("15:04", sc.Time); err != nil || len(sc.Time) != 5 {
		return invalid("enter the time as HH:MM, e.g. 05:00")
	}
	if loc, err := time.LoadLocation(sc.Timezone); err != nil || sc.Timezone == "" || sc.Timezone == "Local" || loc == nil {
		return invalid("unknown time zone %q (use a name like America/Denver)", sc.Timezone)
	}
	if sc.WaitMinutes < 0 || sc.WaitMinutes > 180 {
		return invalid("wait between 0 and 180 minutes")
	}
	b, _ := json.Marshal(map[string]any{"enabled": sc.Enabled, "time": sc.Time, "timezone": sc.Timezone, "wait_minutes": sc.WaitMinutes})
	return s.putSetting(ctx, "schedule", string(b))
}

// LastScheduledRun is the local date of the last scheduled run ("" if none).
func (s *Store) LastScheduledRun(ctx context.Context) (string, error) {
	return s.setting(ctx, "schedule_last_run")
}

func (s *Store) SetLastScheduledRun(ctx context.Context, date string) error {
	return s.putSetting(ctx, "schedule_last_run", date)
}

func (s *Store) putSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, s.now())
	return err
}

// --------------------------------------------------------- notifications --

// Notify is where and when to tell a reader their paper is ready.
type Notify struct {
	URL       string // the ntfy topic, e.g. https://ntfy.sh/my-long-random-topic
	DeliverAt string // "HH:MM" in the reader's time zone; "" = as soon as it's made
	PaperURL  string // what tapping the notification opens
}

func (s *Store) Notify(ctx context.Context, userID string) (*Notify, error) {
	n := &Notify{}
	err := s.DB.QueryRowContext(ctx, `SELECT url, deliver_at, paper_url FROM notify_settings WHERE user_id = ?`, userID).
		Scan(&n.URL, &n.DeliverAt, &n.PaperURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return n, err
}

// SaveNotify stores the reader's notification settings; an empty URL turns
// notifications off.
func (s *Store) SaveNotify(ctx context.Context, userID string, n Notify) error {
	if strings.TrimSpace(n.URL) == "" {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM notify_settings WHERE user_id = ?`, userID)
		return err
	}
	u, err := checkURL(n.URL)
	if err != nil {
		return err
	}
	if p, _ := url.Parse(u); len(strings.Trim(p.Path, "/")) < 8 || strings.Contains(strings.Trim(p.Path, "/"), "/") {
		return invalid("use the whole topic address, e.g. https://ntfy.sh/ followed by a long, hard-to-guess topic name")
	}
	if len(u) > 500 {
		return invalid("that address is too long")
	}
	if n.DeliverAt != "" {
		if _, err := time.Parse("15:04", n.DeliverAt); err != nil || len(n.DeliverAt) != 5 {
			return invalid("enter the delivery time as HH:MM, e.g. 06:30")
		}
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO notify_settings (user_id, url, deliver_at, paper_url, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET url = excluded.url, deliver_at = excluded.deliver_at,
		paper_url = excluded.paper_url, updated_at = excluded.updated_at`, userID, u, n.DeliverAt, clip(n.PaperURL, 500), s.now())
	return err
}
