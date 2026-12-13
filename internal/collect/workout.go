package collect

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ai-newspaper/internal/netguard"
	"ai-newspaper/internal/store"
)

// Workout reads the sessions planned for today from the reader's Workout
// Tracker, with a read-only token made in that app. It's a private source,
// and the paper prints it as it is: no model sees it.
type Workout struct {
	Store  *store.Store
	Client *http.Client
}

const (
	errWorkoutNoToken  = "No token is saved. Create one in Workout Tracker (Account › Connected apps), then remove this source and add it again."
	errWorkoutToken    = "Workout Tracker didn't accept the token. Create a new one there (Account › Connected apps), then remove this source and add it again."
	errWorkoutNotFound = "That address doesn't answer as a Workout Tracker feed. It's on a port of its own (8081), not the address you open in your browser."
	errWorkoutHTTP     = "The token can't be sent over plain http to that address. Use https, or ask the server's administrator to allow the host."
)

type workoutSession struct {
	Title       string   `json:"title"`
	StartTime   string   `json:"start_time"` // HH:MM
	DurationMin int      `json:"duration_min"`
	Distance    string   `json:"distance"`
	Description string   `json:"description"`
	Exercises   []string `json:"exercises"`
}

func (c *Workout) Collect(ctx context.Context, src store.Source) ([]store.Item, error) {
	u, err := url.Parse(src.Config["url"])
	if err != nil {
		return nil, errUnavailable(errWorkoutNotFound)
	}
	if u.Scheme != "https" && !netguard.AllowedHosts()[strings.ToLower(u.Hostname())] {
		return nil, errUnavailable(errWorkoutHTTP)
	}
	if !src.HasSecret("token") {
		return nil, errUnavailable(errWorkoutNoToken)
	}
	token, err := c.Store.SourceSecret(ctx, src.UserID, src.ID, "token")
	if err != nil {
		return nil, err
	}
	body, err := getAuth(ctx, c.Client, src.Config["url"]+"/api/feed/today", "application/json", token)
	var se *statusError
	if errors.As(err, &se) {
		switch se.code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, errUnavailable(errWorkoutToken)
		case http.StatusNotFound:
			return nil, errUnavailable(errWorkoutNotFound)
		}
	}
	if err != nil {
		return nil, err
	}
	var feed struct {
		Date     string           `json:"date"`
		Sessions []workoutSession `json:"sessions"`
	}
	if json.Unmarshal(body, &feed) != nil {
		return nil, errUnavailable(errWorkoutNotFound)
	}
	if _, err := time.Parse("2006-01-02", feed.Date); err != nil {
		return nil, errUnavailable(errWorkoutNotFound)
	}
	return []store.Item{workoutDay(feed.Date, feed.Sessions)}, nil
}

// workoutDay is one item for the whole day, so a session moved or removed
// since an earlier fetch is gone, and a day with nothing planned is known to
// be one.
func workoutDay(date string, sessions []workoutSession) store.Item {
	var titles []string
	list := []any{}
	for _, s := range sessions {
		titles = append(titles, s.Title)
		list = append(list, map[string]any{"title": s.Title, "start": s.StartTime, "minutes": s.DurationMin,
			"distance": s.Distance, "steps": append(workoutSteps(s.Description), s.Exercises...)})
	}
	title := strings.Join(titles, ", ")
	if title == "" {
		title = "Nothing planned"
	}
	return store.Item{ExternalID: "day:" + date, Title: title, Data: map[string]any{"date": date, "sessions": list}}
}

// workoutSteps splits a session's description into lines. Workout Tracker
// writes "- " steps, indented "- " details of the step above, and a closing
// "*why*" line, which the paper leaves out.
func workoutSteps(desc string) []string {
	out := []string{}
	for _, raw := range strings.Split(desc, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || (len(line) > 2 && line[0] == '*' && line[1] != ' ' && strings.HasSuffix(line, "*")) {
			continue
		}
		text, bullet := strings.CutPrefix(line, "- ")
		if !bullet {
			text, bullet = strings.CutPrefix(line, "* ")
		}
		if bullet && strings.HasPrefix(raw, "  ") && len(out) > 0 {
			out[len(out)-1] += "; " + text
			continue
		}
		out = append(out, text)
	}
	return out
}
