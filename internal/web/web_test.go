package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/collect"
	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/db"
	"ai-newspaper/internal/edition"
	"ai-newspaper/internal/gate"
	"ai-newspaper/internal/store"
)

const pw = "correct horse battery"

type env struct {
	t   *testing.T
	ts  *httptest.Server
	st  *store.Store
	srv *Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	db.Migrate(context.Background(), conn)
	keys, _ := crypto.Parse("1:" + crypto.NewKey())
	st := &store.Store{DB: conn, Keys: keys}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := &Server{Store: st, Log: log, Base: "/paper",
		Sessions: &auth.Sessions{DB: conn, IdleTTL: time.Hour, AbsoluteTTL: time.Hour, Path: "/paper/"},
		Collect: &collect.Runner{Store: st, Log: log, Timeout: time.Second, Collectors: map[string]collect.Collector{
			"rss":     fakeFeed{},
			"search":  collect.Demo{},
			"weather": collect.Demo{},
		}},
		FindFeed: func(ctx context.Context, u string) (string, error) {
			if strings.Contains(u, "127.0.0.1") {
				return collect.FindFeed(ctx, collect.NewClient(5*time.Second), u)
			}
			return u, nil
		},
		Editions: &edition.Builder{Store: st},
		FindPlaces: func(_ context.Context, q string) ([]collect.Place, error) {
			if q == "Nowhere" {
				return nil, nil
			}
			return []collect.Place{{Name: "Golden", Region: "Colorado", Country: "United States", Latitude: 39.75, Longitude: -105.22}}, nil
		}}
	h, err := srv.Handler()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return &env{t: t, ts: ts, st: st, srv: srv}
}

// client is a browser: it keeps cookies and doesn't follow redirects.
func (e *env) client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *env) get(c *http.Client, path string) (int, string, http.Header) {
	e.t.Helper()
	resp, err := c.Get(e.ts.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func (e *env) post(c *http.Client, path string, form url.Values, hdr ...string) (int, string, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func (e *env) login(username string) *http.Client {
	e.t.Helper()
	c := e.client()
	code, body, h := e.post(c, "/paper/login", url.Values{"username": {username}, "password": {pw}})
	if code != http.StatusSeeOther || h.Get("Location") != "/paper/" {
		e.t.Fatalf("login %s: %d %s", username, code, body)
	}
	return c
}

func TestFreshServerSendsEveryoneToSetupOnce(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	for _, p := range []string{"/paper/", "/paper/login", "/paper/settings/sources"} {
		if code, _, h := e.get(c, p); code != http.StatusSeeOther || h.Get("Location") != "/paper/setup" {
			t.Fatalf("%s: %d -> %s", p, code, h.Get("Location"))
		}
	}
	code, _, h := e.post(c, "/paper/setup", url.Values{"username": {"alice"}, "password": {pw}, "password2": {pw}})
	if code != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/paper/settings/interests") {
		t.Fatalf("setup: %d %s", code, h.Get("Location"))
	}
	cookie := h.Get("Set-Cookie")
	for _, want := range []string{"Path=/paper/", "HttpOnly", "SameSite=Lax"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q lacks %s", cookie, want)
		}
	}
	if code, body, _ := e.get(c, h.Get("Location")); code != 200 || !strings.Contains(body, "Your account is ready") {
		t.Fatalf("after setup: %d", code)
	}
	// A second setup is refused: someone else on the network can't take over.
	other := e.client()
	e.post(other, "/paper/setup", url.Values{"username": {"mallory"}, "password": {pw}, "password2": {pw}})
	if n, _ := e.st.CountUsers(context.Background()); n != 1 {
		t.Fatalf("%d users after a second setup", n)
	}
	if u, _ := e.st.UserByID(context.Background(), mustID(t, e, "alice")); !u.IsAdmin {
		t.Fatal("first user is not admin")
	}
}

func mustID(t *testing.T, e *env, username string) string {
	var id string
	if err := e.st.DB.QueryRow(`SELECT id FROM users WHERE username = ?`, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLoginWrongPasswordAndRateLimit(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.client()
	for i := 0; i < 8; i++ {
		if code, _, _ := e.post(c, "/paper/login", url.Values{"username": {"alice"}, "password": {"nope-nope-nope"}}); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	if code, _, _ := e.post(c, "/paper/login", url.Values{"username": {"alice"}, "password": {pw}}); code != http.StatusTooManyRequests {
		t.Fatalf("after 8 failures: %d", code)
	}
}

// With password checks at their limit, everything that needs one says so at
// once and changes nothing, and the attempt isn't held against the reader.
func TestPasswordChecksSayWhenBusy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, true)
	admin := e.login("alice")
	invite, err := e.st.CreateInvite(ctx, mustID(t, e, "alice"), "Bob")
	if err != nil {
		t.Fatal(err)
	}
	old := auth.Hashing
	t.Cleanup(func() { auth.Hashing = old })
	auth.Hashing = gate.New(1, time.Millisecond)
	leave, err := auth.Hashing.Enter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newPw := "another good password"
	for i := range 10 { // more than the limit for wrong passwords
		for _, name := range []string{"alice", "nobody"} {
			code, body, h := e.post(e.client(), "/paper/login", url.Values{"username": {name}, "password": {pw}})
			if code != http.StatusServiceUnavailable || h.Get("Retry-After") == "" || !strings.Contains(body, "busy") {
				t.Fatalf("sign-in %d as %s: %d", i, name, code)
			}
		}
	}
	for path, form := range map[string]url.Values{
		"/paper/join/" + invite:            {"username": {"bob"}, "password": {newPw}, "password2": {newPw}},
		"/paper/settings/users/add":        {"username": {"carol"}, "password": {newPw}},
		"/paper/settings/account/password": {"current_password": {pw}, "new_password": {newPw}, "new_password2": {newPw}},
	} {
		if code, body, _ := e.post(admin, path, form); code != http.StatusServiceUnavailable || !strings.Contains(body, "busy") {
			t.Errorf("%s: %d", path, code)
		}
	}
	leave()
	auth.Hashing = old
	if n, _ := e.st.CountUsers(ctx); n != 1 {
		t.Errorf("%d users", n)
	}
	e.login("alice")
	if code, _, _ := e.post(e.client(), "/paper/join/"+invite, url.Values{"username": {"bob"}, "password": {newPw}, "password2": {newPw}}); code != http.StatusSeeOther {
		t.Errorf("the invitation was used up: %d", code)
	}
}

// Attempts made together count like attempts made one by one.
func TestLoginLimitCountsAttemptsMadeTogether(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	var wg sync.WaitGroup
	var checked, refused atomic.Int32
	for range 16 {
		wg.Go(func() {
			resp, err := http.PostForm(e.ts.URL+"/paper/login", url.Values{"username": {"alice"}, "password": {"nope-nope-nope"}})
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				checked.Add(1)
			case http.StatusTooManyRequests:
				refused.Add(1)
			}
		})
	}
	wg.Wait()
	if checked.Load() != 8 || refused.Load() != 8 {
		t.Fatalf("%d checked and %d refused, want 8 and 8", checked.Load(), refused.Load())
	}
}

func TestSignedOutCantSeeOrChangeAnything(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.client()
	if code, _, h := e.get(c, "/paper/"); code != http.StatusSeeOther || h.Get("Location") != "/paper/login" {
		t.Fatalf("%d %s", code, h.Get("Location"))
	}
	if code, _, _ := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "url": {"https://x.example/f"}}); code != http.StatusUnauthorized {
		t.Fatalf("anonymous add: %d", code)
	}
}

func TestEveryTabRendersAndAdminTabsAreAdminOnly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, false)
	e.st.CreateUser(ctx, "bob", "", pw, false)
	admin, member := e.login("alice"), e.login("bob")
	for _, tab := range []string{"interests", "sources", "preferences", "google", "ai", "users", "account"} {
		if code, body, _ := e.get(admin, "/paper/settings/"+tab); code != 200 {
			t.Errorf("admin %s: %d\n%s", tab, code, body)
		}
	}
	for _, tab := range []string{"ai", "users"} {
		if code, _, _ := e.get(member, "/paper/settings/"+tab); code != http.StatusNotFound {
			t.Errorf("member sees %s: %d", tab, code)
		}
	}
	if code, _, _ := e.post(member, "/paper/settings/ai", url.Values{"local_url": {"http://evil.example"}}); code != http.StatusForbidden {
		t.Errorf("member saved AI settings: %d", code)
	}
	if code, _, _ := e.get(admin, "/paper/settings/nope"); code != http.StatusNotFound {
		t.Errorf("unknown tab: %d", code)
	}
	if code, _, _ := e.get(admin, "/paper/"); code != 200 {
		t.Errorf("home: %d", code)
	}
}

func TestUsersCantTouchEachOthersSources(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	e.st.CreateUser(ctx, "bob", "", pw, false)
	id, _ := e.st.AddSource(ctx, a, store.SourceInput{Kind: "rss", Name: "Alice's secret feed", Config: map[string]string{"url": "https://a.example/f"}})
	bob := e.login("bob")
	if _, body, _ := e.get(bob, "/paper/settings/sources"); strings.Contains(body, "Alice&#39;s secret feed") {
		t.Fatal("bob sees alice's source")
	}
	e.post(bob, "/paper/settings/sources/"+strconv.FormatInt(id, 10)+"/delete", nil)
	if list, _ := e.st.Sources(ctx, a); len(list) != 1 {
		t.Fatal("bob deleted alice's source")
	}
}

func TestAddSourceThenErrorsKeepTheFormAndNeverEchoSecrets(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	code, _, h := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"workout"}, "url": {"https://w.example/api"}, "token": {"tok-do-not-echo"}})
	if code != http.StatusSeeOther || h.Get("Location") != "/paper/settings/sources?saved=source" {
		t.Fatalf("%d %s", code, h.Get("Location"))
	}
	_, body, _ := e.get(c, "/paper/settings/sources")
	if !strings.Contains(body, "token saved") || strings.Contains(body, "tok-do-not-echo") {
		t.Fatal("token missing or echoed")
	}
	code, body, _ = e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"workout"}, "url": {"not a url"}, "token": {"tok-do-not-echo"}})
	if code != http.StatusBadRequest || !strings.Contains(body, "web address") || strings.Contains(body, "tok-do-not-echo") {
		t.Fatalf("bad add: %d echoed=%v", code, strings.Contains(body, "tok-do-not-echo"))
	}
	if !strings.Contains(body, `value="not a url"`) {
		t.Error("form values not kept after an error")
	}
}

func TestCrossOriginPostsAreRefused(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	code, _, _ := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "url": {"https://x.example/f"}},
		"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if code != http.StatusForbidden {
		t.Fatalf("cross-site post: %d", code)
	}
}

func TestSecurityHeadersAndStatic(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	_, _, h := e.get(c, "/paper/setup")
	if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP %q", csp)
	}
	if h.Get("X-Frame-Options") != "DENY" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", h)
	}
	if code, body, _ := e.get(c, "/paper/static/style.css"); code != 200 || !strings.Contains(body, "--paper") {
		t.Errorf("static: %d", code)
	}
	if code, _, h := e.get(c, "/paper"); code != http.StatusMovedPermanently || h.Get("Location") != "/paper/" {
		t.Errorf("bare base: %d %s", code, h.Get("Location"))
	}
}

// fakeFeed works for any address except one containing "broken".
type fakeFeed struct{}

func (fakeFeed) Collect(_ context.Context, src store.Source) ([]store.Item, error) {
	if strings.Contains(src.Config["url"], "broken") {
		return nil, errors.New("HTTP 500")
	}
	return []store.Item{{ExternalID: "a", Title: "Headline A"}, {ExternalID: "b", Title: "Headline B"}}, nil
}

func TestAddingASourceChecksItAtOnce(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Good feed"}, "url": {"https://good.example/feed"}})
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Bad feed"}, "url": {"https://broken.example/feed"}})
	_, body, _ := e.get(c, "/paper/settings/sources")
	if !strings.Contains(body, "2 items") || !strings.Contains(body, "Headline") {
		t.Error("good feed's items not shown")
	}
	if !strings.Contains(body, "Failed") || !strings.Contains(body, "HTTP 500") {
		t.Error("bad feed's failure not shown")
	}
	list, _ := e.st.Sources(context.Background(), mustID(t, e, "alice"))
	var bad store.Source
	for _, s := range list {
		if s.Name == "Bad feed" {
			bad = s
		}
	}
	// Fix the address behind the scenes, then "Check now" turns it green.
	e.st.DB.Exec(`UPDATE sources SET config = json_set(config, '$.url', 'https://fixed.example/feed') WHERE id = ?`, bad.ID)
	code, _, h := e.post(c, "/paper/settings/sources/"+strconv.FormatInt(bad.ID, 10)+"/check", nil)
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "saved=checked") {
		t.Fatalf("check: %d %s", code, h.Get("Location"))
	}
	if s, _ := e.st.SourceByID(context.Background(), bad.UserID, bad.ID); s.LastStatus != "ok" || s.ItemCount != 2 {
		t.Errorf("after check: %+v", s)
	}
	// Someone else's source can't be checked.
	e.st.CreateUser(context.Background(), "bob", "", pw, false)
	if code, _, _ := e.post(e.login("bob"), "/paper/settings/sources/"+strconv.FormatInt(bad.ID, 10)+"/check", nil); code != http.StatusBadRequest {
		t.Errorf("bob checked alice's source: %d", code)
	}
}

func TestPlaceSearch(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	_, body, _ := e.get(c, "/paper/settings/sources?place=Golden")
	if !strings.Contains(body, "Golden, Colorado, United States") || !strings.Contains(body, `name="latitude" value="39.75"`) {
		t.Fatal("place result missing")
	}
	_, body, _ = e.get(c, "/paper/settings/sources?place=Nowhere")
	if !strings.Contains(body, "No places found") {
		t.Fatal("no-result message missing")
	}
}

func TestMakeAndReadTodaysPaperAndRateArticles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	if _, body, _ := e.get(c, "/paper/"); !strings.Contains(body, "Choose your first interests") {
		t.Fatal("empty state without sources")
	}
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"weather"}, "name": {"Home"}, "latitude": {"1"}, "longitude": {"2"}})
	if _, body, _ := e.get(c, "/paper/"); !strings.Contains(body, "Make today's paper now") {
		t.Fatal("no make-now button")
	}
	code, _, h := e.post(c, "/paper/editions/build", nil)
	if code != http.StatusSeeOther || h.Get("Location") != "/paper/?saved=gathering" {
		t.Fatalf("build: %d %s", code, h.Get("Location"))
	}
	e.srv.WaitForJobs()
	_, body, _ := e.get(c, "/paper/")
	for _, want := range []string{"Headline A", "Headline B", "Plain edition", "Partly cloudy", `class="section-head">Tech<`} {
		if !strings.Contains(body, want) {
			t.Errorf("paper lacks %q", want)
		}
	}
	dates, _ := e.st.EditionDates(ctx, a, 5)
	ed, _ := e.st.EditionByDate(ctx, a, dates[0])
	art := ed.Sections[2].Articles[0] // after the front page and the weather
	id := strconv.FormatInt(art.ID, 10)

	code, _, h = e.post(c, "/paper/articles/"+id+"/rate", url.Values{"kind": {"up"}})
	if code != http.StatusSeeOther || !strings.HasSuffix(h.Get("Location"), "#a"+id) {
		t.Fatalf("rate: %d %s", code, h.Get("Location"))
	}
	if _, body, _ = e.get(c, "/paper/"); !strings.Contains(body, `rate-btn on" aria-pressed="true">▲`) {
		t.Error("up rating not shown")
	}
	e.post(c, "/paper/articles/"+id+"/rate", url.Values{"kind": {"clear"}})
	if _, body, _ = e.get(c, "/paper/"); strings.Contains(body, `aria-pressed="true"`) {
		t.Error("cleared rating still shown")
	}
	if code, _, _ := e.post(c, "/paper/articles/"+id+"/rate", url.Values{"kind": {"love"}}); code != http.StatusBadRequest {
		t.Errorf("bad kind: %d", code)
	}

	// Another reader can neither rate nor see alice's paper.
	e.st.CreateUser(ctx, "bob", "", pw, false)
	bob := e.login("bob")
	if code, _, _ := e.post(bob, "/paper/articles/"+id+"/rate", url.Values{"kind": {"down"}}); code != http.StatusBadRequest {
		t.Errorf("bob rated alice's article: %d", code)
	}
	if code, _, _ := e.get(bob, "/paper/editions/"+dates[0]); code != http.StatusNotFound {
		t.Errorf("bob read alice's edition: %d", code)
	}

	if _, body, _ = e.get(c, "/paper/editions/"); !strings.Contains(body, dates[0]) {
		t.Error("back issues list lacks the edition")
	}
	if code, _, _ := e.get(c, "/paper/editions/not-a-date"); code != http.StatusNotFound {
		t.Errorf("bad date: %d", code)
	}
}

func TestInterestsAndSitesWithoutFeeds(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, "<html><head></head><body>a site with no feed</body></html>")
			return
		}
		http.NotFound(w, r)
	}))
	defer site.Close()
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")

	code, _, h := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"search"}, "name": {"Archaeology"},
		"description": {"New digs, ancient DNA"}, "region": {"GB"}, "weight": {"2"}})
	if code != http.StatusSeeOther {
		t.Fatalf("add interest: %d", code)
	}
	srcs, _ := e.st.Sources(ctx, a)
	if len(srcs) != 1 || srcs[0].Kind != "search" || srcs[0].Config["query"] != "Archaeology" ||
		srcs[0].Config["region"] != "GB" || srcs[0].Config["topic"] != "Archaeology" {
		t.Fatalf("interest stored as %+v", srcs)
	}
	topics, _ := e.st.Topics(ctx, a)
	if len(topics) != 1 || topics[0].Name != "Archaeology" || topics[0].Weight != 2 {
		t.Fatalf("topic %+v", topics)
	}
	if code, body, _ := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"search"}, "name": {""}}); code != http.StatusBadRequest ||
		!strings.Contains(body, "short name") {
		t.Fatalf("nameless interest: %d", code)
	}

	// A site with no feed is followed through the search instead.
	code, _, h = e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "url": {site.URL + "/"}, "topic": {"History"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "saved=site") {
		t.Fatalf("site fallback: %d %s", code, h.Get("Location"))
	}
	srcs, _ = e.st.Sources(ctx, a)
	var found bool
	for _, s := range srcs {
		if s.Config["site"] == "127.0.0.1" && s.Config["query"] == "site:127.0.0.1" && s.Config["topic"] == "History" && s.Kind == "search" {
			found = true
		}
	}
	if !found {
		t.Fatalf("site source %+v", srcs)
	}
	if _, body, _ := e.get(c, "/paper/settings/sources"); !strings.Contains(body, "following 127.0.0.1 through news search") {
		t.Error("site source not described")
	}
}

func TestNotificationSettings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	if code, body, _ := e.post(c, "/paper/settings/notify", url.Values{"notify_url": {"https://ntfy.sh/x"}}); code != http.StatusBadRequest ||
		!strings.Contains(body, "hard-to-guess") {
		t.Fatalf("short topic: %d", code)
	}
	code, _, _ := e.post(c, "/paper/settings/notify", url.Values{"notify_url": {"https://ntfy.sh/morning-paper-k3j9x2q8"}, "deliver_at": {"06:30"}})
	if code != http.StatusSeeOther {
		t.Fatalf("save: %d", code)
	}
	n, _ := e.st.Notify(ctx, a)
	if n == nil || n.DeliverAt != "06:30" || !strings.HasSuffix(n.PaperURL, "/paper/") || !strings.HasPrefix(n.PaperURL, "http://127.0.0.1:") {
		t.Fatalf("%+v", n)
	}
	e.post(c, "/paper/settings/notify", url.Values{"notify_url": {""}})
	if n, _ := e.st.Notify(ctx, a); n != nil {
		t.Fatal("not turned off")
	}
}
