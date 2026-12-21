package store

import (
	"context"
	"time"
)

// How far back an interest looks. News is stale in a day, but a weekly
// listing of things to do is worth reading all week. A feed or site in an
// interest's section looks as far back as the interest.

// ReachWeek is the reach of an interest in listings and events.
const ReachWeek = "week"

// ReachOption is one choice in the settings form.
type ReachOption struct{ Value, Label string }

// Reaches are the choices, the usual one first.
var Reaches = []ReachOption{{"", "News (from the last day)"}, {ReachWeek, "Listings and events (from the last week)"}}

// Reach is how long a source's items stay worth printing, by its reach
// setting; 0 means the paper's usual window for news.
func Reach(v string) time.Duration {
	if v == ReachWeek {
		return 7 * 24 * time.Hour
	}
	return 0
}

// reachSQL is the reach of source s: its own, or else that of the interest
// whose section it prints in.
const reachSQL = `COALESCE(NULLIF(json_extract(s.config, '$.reach'), ''), (SELECT json_extract(o.config, '$.reach')
	FROM sources o WHERE o.user_id = s.user_id AND o.kind = 'search' AND COALESCE(json_extract(o.config, '$.site'), '') = ''
	AND lower(json_extract(o.config, '$.topic')) = lower(json_extract(s.config, '$.topic'))
	AND COALESCE(json_extract(o.config, '$.reach'), '') <> '' ORDER BY o.id LIMIT 1), '')`

// ReachOf is how far back a source looks, its interest's reach included.
func (s *Store) ReachOf(ctx context.Context, sourceID int64) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT `+reachSQL+` FROM sources s WHERE s.id = ?`, sourceID).Scan(&v)
	return v, err
}

// PrintedBefore is the items printed in the user's editions of the days
// before date, back to days before it: a story that looks back a week is
// printed once, not every day it's still fresh. A remade edition of date
// itself doesn't count.
func (s *Store) PrintedBefore(ctx context.Context, userID, date string, days int) (map[int64]bool, error) {
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil, invalid("bad edition date %q", date)
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT a.item_id FROM articles a
		JOIN sections c ON c.id = a.section_id JOIN editions e ON e.id = c.edition_id
		WHERE e.user_id = ? AND e.date < ? AND e.date >= ? AND a.item_id IS NOT NULL`,
		userID, date, d.AddDate(0, 0, -days).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
