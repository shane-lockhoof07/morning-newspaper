package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"
)

// Signal is one rating, as learning sees it: the reader's latest rating of
// a story (a rating that was taken back doesn't count).
type Signal struct {
	Headline   string
	Topic      string
	SourceID   int64
	SourceName string
	Up         bool
	At         time.Time
}

// Signals returns the reader's ratings since the cutoff, newest first.
func (s *Store) Signals(ctx context.Context, userID string, since time.Time) ([]Signal, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT f.headline, f.topic, COALESCE(f.source_id, 0),
		COALESCE(src.name, (SELECT a.source_name FROM articles a WHERE a.id = f.article_id), ''), f.kind, f.created_at
		FROM feedback f LEFT JOIN sources src ON src.id = f.source_id
		WHERE f.user_id = ? AND f.section <> 'mail' AND f.created_at >= ? AND f.kind IN ('up', 'down', 'more', 'less', 'clear')
		AND f.id = (SELECT MAX(g.id) FROM feedback g WHERE g.user_id = f.user_id AND g.headline = f.headline
			AND g.kind IN ('up', 'down', 'more', 'less', 'clear'))
		ORDER BY f.id DESC LIMIT 500`, userID, since.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Signal
	for rows.Next() {
		var sg Signal
		var kind, at string
		if err := rows.Scan(&sg.Headline, &sg.Topic, &sg.SourceID, &sg.SourceName, &kind, &at); err != nil {
			return nil, err
		}
		if kind == "clear" {
			continue
		}
		sg.Up = kind == "up" || kind == "more"
		sg.At, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, sg)
	}
	return out, rows.Err()
}

func embedKey(model, text string) string {
	sum := sha256.Sum256([]byte(model + "\x00" + text))
	return hex.EncodeToString(sum[:])
}

// Embeddings returns the cached vectors of texts (nil where not cached)
// and marks them used.
func (s *Store) Embeddings(ctx context.Context, model string, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	now := s.now()
	for i, t := range texts {
		var blob []byte
		err := s.DB.QueryRowContext(ctx, `SELECT vec FROM embeddings WHERE key = ?`, embedKey(model, t)).Scan(&blob)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[i] = decodeVec(blob)
		s.DB.ExecContext(ctx, `UPDATE embeddings SET used_at = ? WHERE key = ?`, now, embedKey(model, t))
	}
	return out, nil
}

// SaveEmbedding caches a text's vector.
func (s *Store) SaveEmbedding(ctx context.Context, model, text string, vec []float32) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO embeddings (key, model, vec, used_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET vec = excluded.vec, used_at = excluded.used_at`,
		embedKey(model, text), model, encodeVec(vec), s.now())
	return err
}

// PruneEmbeddings drops vectors not used since the cutoff.
func (s *Store) PruneEmbeddings(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM embeddings WHERE used_at < ?`, cutoff.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func encodeVec(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func decodeVec(b []byte) []float32 {
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

// Learned is the state of the reader's learned note.
type Learned struct {
	Note    string    // as it stands (the reader may have edited it)
	ByModel string    // as the model last wrote it
	At      time.Time // when the model last wrote it (zero: never)
}

// Edited reports whether the reader changed the note since the model wrote it.
func (l Learned) Edited() bool {
	return strings.TrimSpace(l.Note) != strings.TrimSpace(l.ByModel)
}

func (s *Store) Learned(ctx context.Context, userID string) (Learned, error) {
	var l Learned
	var at string
	err := s.DB.QueryRowContext(ctx, `SELECT learned_note, learned_by_model, learned_at FROM user_prefs WHERE user_id = ?`, userID).
		Scan(&l.Note, &l.ByModel, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return l, nil
	}
	l.At, _ = time.Parse(time.RFC3339Nano, at)
	return l, err
}

// SaveLearned stores a note the model wrote.
func (s *Store) SaveLearned(ctx context.Context, userID, note string) error {
	note = clip(note, 4000)
	now := s.now()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO user_prefs (user_id, learned_note, learned_by_model, learned_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET learned_note = excluded.learned_note, learned_by_model = excluded.learned_by_model,
		learned_at = excluded.learned_at, updated_at = excluded.updated_at`, userID, note, note, now, now)
	return err
}
