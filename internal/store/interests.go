package store

import (
	"context"
	"encoding/json"
	"strings"
)

// An interest is a subject the reader named, found by a news search. It is
// stored as a "search" source plus the topic of the same name, which holds
// how much of it they want; the reader sees and edits the two as one.

// IsInterest tells an interest from a site without a feed, which is followed
// through the same search.
func (s Source) IsInterest() bool { return s.Kind == "search" && s.Config["site"] == "" }

// sharesTopic reports whether any other source prints in this section.
func sharesTopic(all []Source, id int64, topic string) bool {
	for _, o := range all {
		if o.ID != id && strings.EqualFold(o.Config["topic"], topic) {
			return true
		}
	}
	return false
}

// interest is one of the reader's interests, with all their sources.
func (s *Store) interest(ctx context.Context, userID string, id int64) (*Source, []Source, error) {
	cur, err := s.SourceByID(ctx, userID, id)
	if err != nil {
		return nil, nil, err
	}
	if !cur.IsInterest() {
		return nil, nil, ErrNotFound
	}
	all, err := s.Sources(ctx, userID)
	return cur, all, err
}

const deleteTopicNamed = `DELETE FROM topics WHERE user_id = ? AND lower(name) = lower(?)`

// UpdateInterest changes an interest and how much of it the reader wants.
// A new name takes the section's past ratings with it, unless another
// source still prints under the old one.
func (s *Store) UpdateInterest(ctx context.Context, userID string, id int64, in SourceInput, weight float64) error {
	cur, all, err := s.interest(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := checkWeight(weight); err != nil {
		return err
	}
	in.Kind = "search"
	delete(in.Config, "site")
	if err := s.validateSource(&in); err != nil {
		return err
	}
	for _, o := range all {
		if o.ID != id && o.IsInterest() && strings.EqualFold(o.Name, in.Name) {
			return invalid("you already have an interest called %s", o.Name)
		}
	}
	old := cur.Config["topic"]
	b, _ := json.Marshal(in.Config)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sources SET name = ?, config = ? WHERE id = ? AND user_id = ?`,
		in.Name, string(b), id, userID); err != nil {
		return err
	}
	if old != in.Name && !sharesTopic(all, id, old) {
		if _, err := tx.ExecContext(ctx, deleteTopicNamed, userID, old); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feedback SET topic = ? WHERE user_id = ? AND topic = ? AND section <> 'mail'`,
			in.Name, userID, old); err != nil {
			return err
		}
	}
	// One row per section, however it was capitalised before.
	if _, err := tx.ExecContext(ctx, deleteTopicNamed, userID, in.Name); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO topics (user_id, name, weight) VALUES (?, ?, ?)`, userID, in.Name, weight); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteInterest removes an interest and, unless another source prints in
// the same section, its amount.
func (s *Store) DeleteInterest(ctx context.Context, userID string, id int64) error {
	cur, all, err := s.interest(ctx, userID, id)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE id = ? AND user_id = ?`, id, userID); err != nil {
		return err
	}
	if topic := cur.Config["topic"]; !sharesTopic(all, id, topic) {
		if _, err := tx.ExecContext(ctx, deleteTopicNamed, userID, topic); err != nil {
			return err
		}
	}
	return tx.Commit()
}
