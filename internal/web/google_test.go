package web

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/google"
)

// fakeGoogle plays Google's sign-in, Calendar and Gmail.
type fakeGoogle struct {
	mu        sync.Mutex
	challenge string // from the sign-in link
	refresh   string // the refresh token that still works
	revoked   []string
}

func b64(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }

func (f *fakeGoogle) handler(t *testing.T) http.Handler {
	today := time.Now().UTC()
	day := func(d, h int) string {
		return time.Date(today.Year(), today.Month(), today.Day()+d, h, 0, 0, 0, time.UTC).Format(time.RFC3339)
	}
	date := func(d int) string { return today.AddDate(0, 0, d).Format("2006-01-02") }
	reply := func(w http.ResponseWriter, v any) { json.NewEncoder(w).Encode(v) }
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Form.Get("client_secret") != "shh-secret" {
			w.WriteHeader(401)
			reply(w, map[string]string{"error": "invalid_client"})
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "good-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge ||
				!strings.HasSuffix(r.Form.Get("redirect_uri"), "/paper/google/callback") {
				w.WriteHeader(400)
				reply(w, map[string]string{"error": "invalid_grant"})
				return
			}
			reply(w, map[string]any{"access_token": "acc", "refresh_token": f.refresh, "expires_in": 3600,
				"scope": google.ScopeCalendar + " " + google.ScopeGmail})
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.refresh {
				w.WriteHeader(400)
				reply(w, map[string]string{"error": "invalid_grant"})
				return
			}
			reply(w, map[string]any{"access_token": "acc", "expires_in": 3600})
		}
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.Form.Get("token"))
		f.mu.Unlock()
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer acc" {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /gmail/users/me/profile", auth(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"emailAddress": "alice@example.com"})
	}))
	mux.HandleFunc("GET /gmail/users/me/messages", auth(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("q"), "newer_than:1d") {
			t.Errorf("mail query %q", r.URL.Query().Get("q"))
		}
		reply(w, map[string]any{"messages": []map[string]string{{"id": "m1"}, {"id": "m2"}}})
	}))
	ms := fmt.Sprint(time.Now().Add(-time.Hour).UnixMilli())
	mux.HandleFunc("GET /gmail/users/me/messages/m1", auth(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"id": "m1", "threadId": "t1", "labelIds": []string{"INBOX", "UNREAD"}, "internalDate": ms,
			"snippet": "The school trip is on Friday",
			"payload": map[string]any{"mimeType": "multipart/alternative", "headers": []map[string]string{
				{"name": "From", "value": "\"Oak School\" <office@oak.example>"}, {"name": "Subject", "value": "=?UTF-8?Q?Trip_on_Friday?="}},
				"parts": []map[string]any{
					{"mimeType": "text/plain", "body": map[string]string{"data": b64("Dear parents,\r\nThe school trip is on Friday. Please sign the form by Wednesday.\r\n\r\nOn Mon, Bob wrote:\r\n> old stuff")}},
					{"mimeType": "text/html", "body": map[string]string{"data": b64("<p>html version</p>")}},
				}}})
	}))
	mux.HandleFunc("GET /gmail/users/me/messages/m2", auth(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"id": "m2", "threadId": "t2", "internalDate": ms, "snippet": "Deals",
			"payload": map[string]any{"mimeType": "text/html", "headers": []map[string]string{
				{"name": "From", "value": "shop@deals.example"}, {"name": "Subject", "value": "50% off"},
				{"name": "List-Unsubscribe", "value": "<mailto:x@deals.example>"}},
				"body": map[string]string{"data": b64("<html><body><p>Big <b>sale</b> today.</p></body></html>")}}})
	}))
	mux.HandleFunc("GET /cal/users/me/calendarList", auth(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"items": []map[string]any{
			{"id": "alice@example.com", "summary": "alice@example.com", "primary": true, "selected": true},
			{"id": "family", "summary": "Family", "selected": true},
			{"id": "unticked", "summary": "Sports", "selected": false},
			{"id": "keara", "summary": "Keara's Schedule", "selected": true},
		}})
	}))
	mux.HandleFunc("GET /cal/calendars/{id}/events", auth(func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "alice@example.com":
			reply(w, map[string]any{"items": []map[string]any{
				{"id": "e1", "summary": "Dentist", "location": "12 Main St", "start": map[string]string{"dateTime": day(0, 9)}, "end": map[string]string{"dateTime": day(0, 10)}},
				{"id": "e2", "summary": "Declined meeting", "start": map[string]string{"dateTime": day(0, 11)}, "end": map[string]string{"dateTime": day(0, 12)},
					"attendees": []map[string]any{{"self": true, "responseStatus": "declined"}}},
				{"id": "e3", "status": "cancelled", "summary": "Cancelled", "start": map[string]string{"dateTime": day(0, 13)}, "end": map[string]string{"dateTime": day(0, 14)}},
			}})
		case "family":
			reply(w, map[string]any{"items": []map[string]any{
				{"id": "f1", "summary": "School trip", "start": map[string]string{"date": date(1)}, "end": map[string]string{"date": date(2)}},
			}})
		case "keara":
			reply(w, map[string]any{"items": []map[string]any{
				{"id": "k1", "summary": "Excision Surgery Day!", "creator": map[string]any{"email": "keara@example.com"},
					"organizer": map[string]any{"email": "keara", "displayName": "Keara's Schedule"},
					"start":     map[string]string{"date": date(0)}, "end": map[string]string{"date": date(1)}},
				{"id": "k2", "summary": "Date night", "creator": map[string]any{"email": "keara@example.com"},
					"attendees": []map[string]any{{"email": "alice@example.com", "self": true, "responseStatus": "accepted"}},
					"start":     map[string]string{"dateTime": day(0, 19)}, "end": map[string]string{"dateTime": day(0, 21)}},
			}})
		default:
			t.Errorf("read a calendar that isn't shown: %s", r.PathValue("id"))
		}
	}))
	return mux
}

func TestGoogleConnectCollectAndDisconnect(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	fake := &fakeGoogle{refresh: "ref-1"}
	gs := httptest.NewServer(fake.handler(t))
	defer gs.Close()
	ep := google.Endpoints{Auth: gs.URL + "/auth", Token: gs.URL + "/token", Revoke: gs.URL + "/revoke",
		Calendar: gs.URL + "/cal", Gmail: gs.URL + "/gmail"}
	e.srv.GoogleEndpoints, e.srv.GoogleClient = ep, gs.Client()
	e.srv.Collect.Collectors["google_calendar"] = &collect.Google{Store: e.st, Client: gs.Client(), Endpoints: ep}
	e.srv.Collect.Collectors["gmail"] = &collect.Google{Store: e.st, Client: gs.Client(), Endpoints: ep}
	e.srv.Collect.Timeout = 10 * time.Second

	admin, _ := e.st.CreateUser(ctx, "admin", "", pw, true)
	e.st.CreateUser(ctx, "bob", "", pw, false)
	_ = admin
	// Not set up: readers are told to ask; the admin sees the guide with the address to register.
	bob := e.login("bob")
	if _, body, _ := e.get(bob, "/paper/settings/google"); !strings.Contains(body, "Ask your administrator") || strings.Contains(body, "Step-by-step") {
		t.Fatal("reader view before setup")
	}
	if code, _, _ := e.post(bob, "/paper/settings/google/app", url.Values{"client_id": {"x.apps.googleusercontent.com"}}); code != http.StatusForbidden {
		t.Fatalf("a reader set the Google app: %d", code)
	}
	c := e.login("admin")
	_, body, _ := e.get(c, "/paper/settings/google")
	if !strings.Contains(body, "Step-by-step") || !strings.Contains(body, e.ts.URL+"/paper/google/callback") {
		t.Fatalf("admin guide:\n%s", body)
	}
	if code, body, _ := e.post(c, "/paper/settings/google/app", url.Values{"client_id": {"not-an-id"}, "client_secret": {"s"}}); code != http.StatusBadRequest || !strings.Contains(body, "googleusercontent.com") {
		t.Fatalf("bad id accepted: %d", code)
	}
	if code, _, _ := e.post(c, "/paper/settings/google/app", url.Values{"client_id": {"123-abc.apps.googleusercontent.com"}, "client_secret": {"shh-secret"}}); code != http.StatusSeeOther {
		t.Fatalf("save app: %d", code)
	}
	if _, body, _ := e.get(c, "/paper/settings/google"); strings.Contains(body, "shh-secret") || !strings.Contains(body, "ending in cret") {
		t.Fatal("secret shown, or not marked saved")
	}

	// The settings page's policy must let its form's redirect go to Google
	// (Chrome checks form-action on redirects after a form post), and nothing
	// else may be loosened.
	_, _, ph := e.get(c, "/paper/settings/google")
	if got := ph.Get("Content-Security-Policy"); got != "default-src 'none'; style-src 'self'; img-src 'self'; "+
		"form-action 'self' https://accounts.google.com; frame-ancestors 'none'; base-uri 'none'" {
		t.Errorf("CSP %q", got)
	}
	if !strings.HasPrefix(google.Live.Auth, "https://accounts.google.com/") {
		t.Errorf("the sign-in host changed (%s): update form-action in the CSP", google.Live.Auth)
	}

	// Connect: off to Google with PKCE and a state cookie.
	code, _, h := e.post(c, "/paper/google/connect", url.Values{"calendar": {"on"}, "gmail": {"on"}})
	if code != http.StatusSeeOther {
		t.Fatalf("connect: %d", code)
	}
	to, _ := url.Parse(h.Get("Location"))
	q := to.Query()
	if !strings.HasPrefix(h.Get("Location"), gs.URL+"/auth?") || q.Get("client_id") != "123-abc.apps.googleusercontent.com" ||
		q.Get("access_type") != "offline" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" ||
		!strings.Contains(q.Get("scope"), "calendar.readonly") || !strings.Contains(q.Get("scope"), "gmail.readonly") ||
		q.Get("redirect_uri") != e.ts.URL+"/paper/google/callback" {
		t.Fatalf("auth url %s", h.Get("Location"))
	}
	fake.challenge = q.Get("code_challenge")
	// A forged return (wrong state) is refused.
	if code, body, _ := e.get(c, "/paper/google/callback?code=good-code&state=forged"); code != http.StatusBadRequest || !strings.Contains(body, "expired") {
		t.Fatalf("forged state: %d", code)
	}
	// The cookie was used up by that attempt; start again, then come back properly.
	_, _, h = e.post(c, "/paper/google/connect", url.Values{"calendar": {"on"}, "gmail": {"on"}})
	to, _ = url.Parse(h.Get("Location"))
	fake.challenge = to.Query().Get("code_challenge")
	code, body, h = e.get(c, "/paper/google/callback?code=good-code&state="+url.QueryEscape(to.Query().Get("state")))
	if code != http.StatusSeeOther || h.Get("Location") != "/paper/settings/google?saved=google" {
		t.Fatalf("callback: %d %s %s", code, h.Get("Location"), body)
	}
	if _, body, _ := e.get(c, "/paper/settings/google"); !strings.Contains(body, "alice@example.com") || !strings.Contains(body, "Calendar and Gmail") {
		t.Fatal("not shown as connected")
	}

	// Make today's paper: calendar and mail are collected and printed.
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	_, body, _ = e.get(c, "/paper/")
	for _, want := range []string{"Your day", "Dentist", "9:00 AM – 10:00 AM", "12 Main St", "School trip", "All day",
		"Your inbox", "Trip on Friday", "Oak School", "Please sign the form by Wednesday"} {
		if !strings.Contains(body, want) {
			t.Errorf("paper lacks %q", want)
		}
	}
	// Keara's event on her shared calendar is marked as hers; one she
	// invited the reader to is the reader's.
	if !strings.Contains(body, `Excision Surgery Day! <span class="ev-who">Keara</span>`) {
		t.Error("Keara's event isn't marked as hers")
	}
	if !strings.Contains(body, "Date night") || strings.Contains(body, `Date night <span class="ev-who">`) {
		t.Error("an event the reader is invited to is marked as someone else's")
	}
	for _, unwanted := range []string{"Declined meeting", "Cancelled", "old stuff"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("paper shows %q", unwanted)
		}
	}
	// People before newsletters.
	if i, j := strings.Index(body, "Trip on Friday"), strings.Index(body, "50% off"); i < 0 || j < 0 || i > j {
		t.Errorf("mail order: %d %d", i, j)
	}

	// With no news sources, the paper says where to add them.
	if !strings.Contains(body, "no news in your paper yet") {
		t.Error("no hint about adding news")
	}

	// The reader's say over their mail. Ratings stay with mail: never in the
	// news ratings, which reach news prompts and the learned note.
	m := regexp.MustCompile(`id="a(\d+)">\s*<span class="mail-from">shop@deals`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, "Less mail like this") || !strings.Contains(body, "Hide mail from shop@deals.example") {
		t.Fatalf("no mail controls:\n%s", body)
	}
	deal := m[1]
	e.post(c, "/paper/articles/"+deal+"/rate", url.Values{"kind": {"down"}})
	if rs, _ := e.st.MailRatings(ctx, admin, 10); len(rs) != 1 || rs[0].Up || rs[0].Subject != "50% off" || rs[0].Sender != "shop@deals.example" {
		t.Errorf("mail ratings %+v", rs)
	}
	if sig, _ := e.st.Signals(ctx, admin, time.Time{}); len(sig) != 0 {
		t.Errorf("mail rating counted as news: %+v", sig)
	}
	if rs, _ := e.st.RecentRatings(ctx, admin, 10); len(rs) != 0 {
		t.Errorf("mail rating in news ratings: %+v", rs)
	}
	if code, _, _ := e.post(c, "/paper/settings/google/mail", url.Values{"mail_note": {"Only school and bills."}}); code != http.StatusSeeOther {
		t.Errorf("save mail note: %d", code)
	}
	if n, _ := e.st.MailNote(ctx, admin); n != "Only school and bills." {
		t.Errorf("mail note %q", n)
	}
	// Bob can't hide Alice's senders.
	if code, b, _ := e.post(bob, "/paper/articles/"+deal+"/hide-sender", nil); code == http.StatusSeeOther || !strings.Contains(b, "no longer exists") {
		t.Errorf("bob hid a sender: %d %s", code, b)
	}
	if hs, _ := e.st.HiddenSenders(ctx, admin); len(hs) != 0 {
		t.Errorf("hidden by someone else: %+v", hs)
	}
	hcode, _, hh := e.post(c, "/paper/articles/"+deal+"/hide-sender", nil)
	if hcode != http.StatusSeeOther || !strings.Contains(hh.Get("Location"), "hidden=1") {
		t.Fatalf("hide: %d %v", hcode, hh)
	}
	if _, body, _ := e.get(c, hh.Get("Location")); strings.Contains(body, "50% off") || !strings.Contains(body, "Hidden.") || !strings.Contains(body, "Trip on Friday") {
		t.Errorf("after hiding:\n%s", body)
	}
	// Remade, the paper still leaves them out; Settings can let them back in.
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	if _, body, _ := e.get(c, "/paper/"); strings.Contains(body, "50% off") {
		t.Error("hidden sender back in the remade paper")
	}
	if _, body, _ := e.get(c, "/paper/settings/google"); !strings.Contains(body, "shop@deals.example") || !strings.Contains(body, "Only school and bills.") {
		t.Errorf("settings lack hidden sender or note:\n%s", body)
	}
	e.post(c, "/paper/settings/google/show", url.Values{"address": {"shop@deals.example"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	if _, body, _ := e.get(c, "/paper/"); !strings.Contains(body, "50% off") {
		t.Error("shown again, but still missing")
	}

	// Access revoked at Google: the source says to reconnect.
	fake.mu.Lock()
	fake.refresh = "ref-2"
	fake.mu.Unlock()
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	if _, body, _ := e.get(c, "/paper/settings/google"); !strings.Contains(body, "Reconnect in Settings") {
		t.Errorf("revoked access not reported:\n%s", body)
	}

	// Disconnect: token revoked at Google, sources and their items gone.
	if code, _, h := e.post(c, "/paper/google/disconnect", nil); code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "disconnected") {
		t.Fatalf("disconnect: %d", code)
	}
	srcs, _ := e.st.Sources(ctx, admin)
	for _, s := range srcs {
		if s.Kind == "google_calendar" || s.Kind == "gmail" {
			t.Errorf("source left: %+v", s)
		}
	}
	if acct, _ := e.st.GoogleAccount(ctx, admin); acct != nil {
		t.Error("account left")
	}
	if rs, _ := e.st.MailRatings(ctx, admin, 10); len(rs) != 0 {
		t.Errorf("mail ratings left: %+v", rs)
	}
	if len(fake.revoked) != 1 || fake.revoked[0] != "ref-1" {
		t.Errorf("revoked %v", fake.revoked)
	}
}

func TestRedirectProblem(t *testing.T) {
	s := &Server{Base: "/paper", Hops: 1}
	for host, want := range map[string]string{
		"homeserver":                 "short network name",
		"192.168.1.20":               "IP address",
		"paper.lan":                  "private network name",
		"homeserver.tail1234.ts.net": "",
		"localhost:8080":             "",
	} {
		r := httptest.NewRequest("GET", "http://"+host+"/paper/settings/google", nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		if got := s.redirectProblem(r); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q", host, got)
		}
	}
	r := httptest.NewRequest("GET", "http://paper.example.com/paper/", nil)
	if got := s.redirectProblem(r); !strings.Contains(got, "https") {
		t.Errorf("plain http: %q", got)
	}
}
