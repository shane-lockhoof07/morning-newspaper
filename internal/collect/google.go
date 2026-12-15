package collect

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ai-newspaper/internal/google"
	"ai-newspaper/internal/store"
)

// Google reads the reader's calendar and mail through their own Google
// connection (read-only). Both are private sources: only the reader's own
// model ever sees them, unless they chose "Cloud for everything".
type Google struct {
	Store     *store.Store
	Client    *http.Client
	Endpoints google.Endpoints // zero: Google's real ones
	Now       func() time.Time
}

// errReconnect is shown on the source when access is gone.
const errReconnect = "Google access has expired or was removed. Reconnect in Settings › Google."

func (g *Google) app(ctx context.Context, src store.Source) (*google.App, string, error) {
	cfg, err := g.Store.GoogleApp(ctx)
	if err != nil {
		return nil, "", err
	}
	if !cfg.Configured() {
		return nil, "", errUnavailable("Google isn't set up on this server. An administrator can do it in Settings › Google.")
	}
	secret, err := g.Store.GoogleSecret(ctx)
	if err != nil {
		return nil, "", err
	}
	refresh, err := g.Store.GoogleRefreshToken(ctx, src.UserID)
	if err != nil {
		return nil, "", err
	}
	if refresh == "" {
		return nil, "", errUnavailable("Google isn't connected. Connect it in Settings › Google.")
	}
	app := &google.App{ClientID: cfg.ClientID, ClientSecret: secret, Endpoints: g.Endpoints, Client: g.Client}
	tok, err := app.Refresh(ctx, refresh)
	if err != nil {
		return nil, "", g.fail(src.UserID, err)
	}
	return app, tok.Access, nil
}

// fail turns a Google error into what the reader sees, and marks the
// connection broken when access is gone.
func (g *Google) fail(userID string, err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if errors.Is(err, google.ErrRevoked) {
		g.Store.MarkGoogle(ctx, userID, false, errReconnect)
		return errUnavailable(errReconnect)
	}
	if api, ok := google.NotEnabled(err); ok {
		return errUnavailable("The " + api + " isn't switched on in this server's Google Cloud project. An administrator can enable it (see Settings › Google).")
	}
	return err
}

func (g *Google) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Google) Collect(ctx context.Context, src store.Source) ([]store.Item, error) {
	app, access, err := g.app(ctx, src)
	if err != nil {
		return nil, err
	}
	var items []store.Item
	switch src.Kind {
	case "google_calendar":
		items, err = g.calendar(ctx, app, access, src)
	case "gmail":
		items, err = g.gmail(ctx, app, access, src)
	default:
		return nil, errUnavailable("This kind of source isn't supported.")
	}
	if err != nil {
		return nil, g.fail(src.UserID, err)
	}
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	g.Store.MarkGoogle(mctx, src.UserID, true, "")
	return items, nil
}

// calendar collects today's and the next days' events, in the reader's time.
func (g *Google) calendar(ctx context.Context, app *google.App, access string, src store.Source) ([]store.Item, error) {
	prefs, err := g.Store.Prefs(ctx, src.UserID)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(prefs.Timezone)
	if err != nil {
		loc = time.UTC
	}
	days := 2
	if src.Config["days"] == "1" {
		days = 1
	} else if src.Config["days"] == "3" {
		days = 3
	}
	now := g.now().In(loc)
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	evs, err := app.Events(ctx, access, from, from.AddDate(0, 0, days), loc)
	if err != nil {
		return nil, err
	}
	var out []store.Item
	for _, e := range evs {
		data := map[string]any{"kind": "event", "calendar": e.Calendar, "all_day": e.AllDay,
			"start": e.Start.In(loc).Format(time.RFC3339), "end": e.End.In(loc).Format(time.RFC3339)}
		if e.Location != "" {
			data["location"] = e.Location
		}
		if e.Owner != "" {
			data["owner"] = e.Owner
		} else if e.Shared {
			data["shared"] = true
		}
		out = append(out, store.Item{ExternalID: e.ID + "@" + e.Start.UTC().Format(time.RFC3339), URL: safeLink(e.Link),
			Title: e.Title, Body: Text(e.Notes), Data: data, PublishedAt: e.Start})
	}
	return out, nil
}

// gmail collects the last day's mail (not promotions or social).
func (g *Google) gmail(ctx context.Context, app *google.App, access string, src store.Source) ([]store.Item, error) {
	msgs, err := app.Messages(ctx, access, src.Config["query"], 30)
	if err != nil {
		return nil, err
	}
	// Open the message in the right account when the reader has several.
	link := "https://mail.google.com/mail/u/0/"
	if acct, err := g.Store.GoogleAccount(ctx, src.UserID); err == nil && acct != nil && acct.Email != "" {
		link = "https://mail.google.com/mail/?authuser=" + url.QueryEscape(acct.Email)
	}
	var out []store.Item
	for _, m := range msgs {
		body := m.Text
		if strings.Contains(body, "<") {
			body = Text(body)
		}
		data := map[string]any{"kind": "mail", "from": m.From, "address": m.Address, "unread": m.Unread, "bulk": m.Bulk}
		out = append(out, store.Item{ExternalID: m.ID, URL: link + "#all/" + url.PathEscape(m.ThreadID),
			Title: m.Subject, Body: tidyMail(body, m.Snippet), Data: data, PublishedAt: m.Date})
	}
	return out, nil
}

// tidyMail keeps the message itself: quoted replies, signatures and long
// footers are cut, and it falls back to Gmail's snippet.
func tidyMail(body, snippet string) string {
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, ">") {
			continue
		}
		if t == "--" || t == "-- " || (strings.HasPrefix(t, "On ") && strings.HasSuffix(t, "wrote:")) {
			break
		}
		keep = append(keep, t)
	}
	s := strings.TrimSpace(reNewlines.ReplaceAllString(strings.Join(keep, "\n"), "\n\n"))
	if s == "" {
		s = snippet
	}
	return clipText(s, 4000)
}

func safeLink(u string) string {
	if strings.HasPrefix(u, "https://") {
		return u
	}
	return ""
}
