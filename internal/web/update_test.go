package web

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ai-newspaper/internal/updater"
)

type fakeUpdater struct {
	answer string // what GET /v1/app says
	err    error
	asked  []string
}

func (f *fakeUpdater) Status(context.Context) (*updater.Status, error) {
	s := &updater.Status{}
	if f.answer == "" {
		return nil, errors.New("no answer")
	}
	return s, json.Unmarshal([]byte(f.answer), s)
}

func (f *fakeUpdater) Update(_ context.Context, to string) error {
	f.asked = append(f.asked, to)
	return f.err
}

func TestUpdates(t *testing.T) {
	const page = "/paper/settings/updates"
	const available = `"app":"ai-newspaper","current":"v1.0.0","latest":"v1.1.0","update_available":true,"release_url":"https://github.com/x/y"`
	e := newEnv(t)
	ctx := context.Background()
	// In this order: the first user is always made an admin.
	for _, u := range []struct {
		name  string
		admin bool
	}{{"alice", true}, {"bob", false}} {
		if _, err := e.st.CreateUser(ctx, u.name, "", pw, u.admin); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeUpdater{answer: `{` + available + `,"can_update":true}`}
	e.srv.Version, e.srv.UpdateCommand = "v1.0.0", "~/update.sh --version {version}"
	admin, form := e.login("alice"), url.Values{"to": {"v1.1.0"}}

	if code, body, _ := e.get(admin, page); code != 200 || !strings.Contains(body, "v1.0.0") || !strings.Contains(body, "--version VERSION") {
		t.Fatalf("without an updater: %d\n%s", code, body)
	}
	if code, _, _ := e.post(admin, page, form); code != 404 {
		t.Fatalf("without an updater, start: %d", code)
	}
	e.srv.Updater = f
	bob := e.login("bob")
	if code, _, _ := e.get(bob, page); code != 404 {
		t.Fatalf("not an admin: %d", code)
	}
	if code, _, _ := e.post(bob, page, form); code != http.StatusForbidden {
		t.Fatalf("not an admin, start: %d", code)
	}
	if code, _, _ := e.post(admin, page, form, "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
		t.Fatalf("from another site: %d", code)
	}
	if code, _, _ := e.post(admin, page, url.Values{"to": {"latest"}}); code != http.StatusBadRequest {
		t.Fatalf("not a version: %d", code)
	}
	if len(f.asked) != 0 {
		t.Fatal("the updater was asked", f.asked)
	}

	const button = `<button>Update to v1.1.0</button>`
	for name, x := range map[string]struct {
		answer string
		want   []string
		not    string
	}{
		"available":   {`{` + available + `,"can_update":true}`, []string{button, "is available", "copied first", "https://github.com/x/y"}, "changes the database"},
		"schema":      {`{` + available + `,"can_update":true,"schema_change":true}`, []string{button, "changes the database"}, "http-equiv"},
		"manual":      {`{` + available + `,"manual_steps":true,"why":["v1.1.0 <b>changes</b> more"]}`, []string{"~/update.sh --version v1.1.0", "v1.1.0 <b>changes</b> more"}, button},
		"on hold":     {`{` + available + `,"why":["on hold: v1.1.0 failed"],"hold":{"reason":"x"},"job":{"from":"v1.0.0","to":"v1.1.0","phase":"done","outcome":"rolled-back","reasons":["it crashed"]}}`, []string{"v1.0.0 was put back", "it crashed", "release-hold ai-newspaper"}, button},
		"newest":      {`{"current":"v1.0.0","latest":"v1.0.0","job":{"from":"v0.9.0","to":"v1.0.0","phase":"done","outcome":"deployed"}}`, []string{"Updated from v0.9.0 to v1.0.0.", "the newest release"}, "<button>Update"},
		"running":     {`{` + available + `,"job":{"from":"v1.0.0","to":"v1.1.0","phase":"backing-up"}}`, []string{`http-equiv="refresh" content="60"`, "Backing up"}, button},
		"watching":    {`{"current":"v1.1.0","latest":"v1.1.0","job":{"from":"v1.0.0","to":"v1.1.0","phase":"watching"}}`, []string{`content="20"`, "watching it"}, button},
		"no answer":   {``, []string{"didn't answer", "Running <strong>v1.0.0</strong>"}, button},
		"odd version": {`{"current":"v1.0.0","latest":"v9; rm -rf","update_available":true,"manual_steps":true}`, []string{"--version VERSION"}, "--version v9"},
	} {
		f.answer = x.answer
		code, raw, _ := e.get(admin, page)
		body := html.UnescapeString(raw)
		for _, want := range x.want {
			if code != 200 || !strings.Contains(body, want) {
				t.Errorf("%s: %d lacks %q\n%s", name, code, want, body)
			}
		}
		if strings.Contains(raw, "<b>changes") || strings.Contains(body, x.not) || !strings.HasSuffix(strings.TrimSpace(body), "</html>") {
			t.Errorf("%s: has %q, or is cut off\n%s", name, x.not, raw)
		}
	}

	f.answer = `{` + available + `,"can_update":true}`
	if code, _, h := e.post(admin, page, form); code != http.StatusSeeOther || h.Get("Location") != page {
		t.Fatalf("start: %d", code)
	}
	if len(f.asked) != 1 || f.asked[0] != "v1.1.0" {
		t.Fatal("asked", f.asked)
	}
	f.err = &updater.Refused{Msg: "the newest release is v1.2.0"}
	if code, body, _ := e.post(admin, page, form); code != http.StatusConflict || !strings.Contains(body, "newest release is v1.2.0") {
		t.Fatalf("refused: %d", code)
	}
	f.err = errors.New("secret detail")
	if code, body, _ := e.post(admin, page, form); code != http.StatusBadGateway || strings.Contains(body, "secret detail") {
		t.Fatalf("no answer: %d", code)
	}
}

func TestUpdaterClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(401)
		case r.Method == "GET" && r.URL.Path == "/v1/app":
			w.Write([]byte(`{"current":"v1.0.0","job":{"phase":"watching"}}`))
		default:
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"busy","code":"busy"}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	if s, err := updater.New(srv.URL+"/", "tok").Status(ctx); err != nil || s.Current != "v1.0.0" || !s.Job.Running() {
		t.Error(s, err)
	}
	var no *updater.Refused
	if err := updater.New(srv.URL, "tok").Update(ctx, "v1.1.0"); !errors.As(err, &no) || no.Msg != "busy" {
		t.Error(err)
	}
	if _, err := updater.New(srv.URL, "bad").Status(ctx); err == nil || errors.As(err, &no) {
		t.Error(err)
	}
}
