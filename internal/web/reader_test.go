package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

func TestEreaderPageAndEpub(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"weather"}, "name": {"Home"}, "latitude": {"1"}, "longitude": {"2"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()

	code, body, _ := e.get(c, "/paper/eink/")
	if code != 200 || !strings.Contains(body, "Headline A") || !strings.Contains(body, "Front page") || strings.Contains(body, "<img") ||
		!strings.Contains(body, "/epub\">Download as an e-book") {
		t.Fatalf("eink %d:\n%s", code, body)
	}
	// An edition page links to both.
	if _, body, _ := e.get(c, "/paper/"); !strings.Contains(body, "E-reader version") {
		t.Error("no e-reader link")
	}
	date := body[strings.Index(body, "/paper/editions/")+len("/paper/editions/"):][:10]
	resp, err := c.Get(e.ts.URL + "/paper/editions/" + date + "/epub")
	if err != nil {
		t.Fatal(err)
	}
	book, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/epub+zip" ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "morning-edition-"+date+".epub") {
		t.Fatalf("epub %d %v", resp.StatusCode, resp.Header)
	}
	z, err := zip.NewReader(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}
	if z.File[0].Name != "mimetype" || z.File[0].Method != zip.Store {
		t.Error("mimetype must be first and stored")
	}
	found := false
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, ".xhtml") && !strings.HasSuffix(f.Name, ".opf") && !strings.HasSuffix(f.Name, ".ncx") {
			continue
		}
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		d := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := d.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s is not well-formed XML: %v\n%s", f.Name, err, b)
			}
		}
		found = found || bytes.Contains(b, []byte("Headline A"))
	}
	if !found {
		t.Error("no story in the book")
	}
	// Someone else's edition is not served.
	e.st.CreateUser(context.Background(), "bob", "", pw, false)
	if code, _, _ := e.get(e.login("bob"), "/paper/editions/"+date+"/epub"); code != http.StatusNotFound {
		t.Errorf("bob got alice's paper: %d", code)
	}
}

func TestDayLabelFollowsTheReadingDay(t *testing.T) {
	for _, c := range []struct{ date, today, want string }{
		{"2026-12-10", "2026-12-10", "Today, Thursday, December 10"},
		{"2026-12-10", "2026-12-09", "Tomorrow, Thursday, December 10"},
		{"2026-12-09", "2026-12-10", "Yesterday, Wednesday, December 9"},
		{"2026-12-12", "2026-12-10", "Saturday, December 12"},
	} {
		if got := dayLabel(c.date, c.today); got != c.want {
			t.Errorf("dayLabel(%s, %s) = %q, want %q", c.date, c.today, got, c.want)
		}
	}
}

func TestOldPaperOffersToday(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	now := time.Now().UTC() // the reader's time zone
	old := now.AddDate(0, 0, -3).Format("2006-01-02")
	if _, err := e.st.SaveEdition(ctx, u, old, []store.SectionInput{{Kind: "calendar", Status: "ok",
		Content: map[string]any{"days": []any{map[string]any{"date": now.Format("2006-01-02"), "label": "Tomorrow"}}}}}); err != nil {
		t.Fatal(err)
	}
	_, body, _ := e.get(c, "/paper/")
	if !strings.Contains(body, "there isn't one for today yet") || !strings.Contains(body, "Make today's paper now") ||
		!strings.Contains(body, "Today, "+now.Format("Monday, January 2")) {
		t.Errorf("home with an old paper:\n%s", body)
	}
	if _, body, _ := e.get(c, "/paper/editions/"+old); strings.Contains(body, "Make today's paper now") || !strings.Contains(body, "Back to the latest paper") {
		t.Errorf("old paper's own page:\n%s", body)
	}
}

// A story whose page was read is printed whole at the back of the book and
// of the e-reader page, linked both ways; one without stays a summary with
// the website's link. Every link inside the book must land somewhere.
func TestEreaderCarriesFullStories(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()

	var artID, itemID int64
	var headline string
	if err := e.st.DB.QueryRowContext(ctx, `SELECT id, item_id, headline FROM articles WHERE item_id IS NOT NULL ORDER BY id LIMIT 1`).
		Scan(&artID, &itemID, &headline); err != nil {
		t.Fatal(err)
	}
	// The test feed gives no links: give the stories some.
	if r, _ := e.st.DB.ExecContext(ctx, `UPDATE articles SET url = 'https://news.example/' || id`); r == nil {
		t.Fatal("no stories to link")
	} else if n, _ := r.RowsAffected(); n < 2 {
		t.Fatalf("the test needs two stories, has %d", n)
	}
	story := "First paragraph of the whole story, with <b>markup</b> & an ampersand.\n\nSecond\nparagraph."
	if err := e.st.SaveItemText(ctx, itemID, "ok", story, ""); err != nil {
		t.Fatal(err)
	}
	// A failed read stays out, however long its text.
	e.st.DB.ExecContext(ctx, `UPDATE items SET text_status = 'failed', text = 'Should not print' WHERE id <> ?`, itemID)

	_, page, _ := e.get(c, "/paper/eink/")
	for _, want := range []string{
		fmt.Sprintf(`<h2 id="a%d">`, artID), fmt.Sprintf(`<a href="#f%d">Read the full story</a>`, artID),
		fmt.Sprintf(`<h2 id="f%d">`, artID), fmt.Sprintf(`<a href="#a%d">Back to`, artID),
		"<p>First paragraph of the whole story, with &lt;b&gt;markup&lt;/b&gt; &amp; an ampersand.</p>", "<p>Second paragraph.</p>",
		"Summary only. <a href=",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("e-reader page lacks %q", want)
		}
	}
	if strings.Contains(page, "Should not print") {
		t.Error("a failed read was printed")
	}

	date := page[strings.Index(page, "/paper/editions/")+len("/paper/editions/"):][:10]
	resp, err := c.Get(e.ts.URL + "/paper/editions/" + date + "/epub")
	if err != nil {
		t.Fatal(err)
	}
	book, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	z, err := zip.NewReader(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		files[strings.TrimPrefix(f.Name, "OEBPS/")] = string(b)
	}
	stories, ok := files["stories.xhtml"]
	if !ok || !strings.Contains(stories, "Second paragraph.") || !strings.Contains(files["content.opf"], `href="stories.xhtml"`) {
		t.Fatalf("no full stories chapter: %v", stories)
	}
	if !strings.Contains(files["toc.ncx"], fmt.Sprintf(`stories.xhtml#f%d`, artID)) || !strings.Contains(files["nav.xhtml"], fmt.Sprintf(`stories.xhtml#f%d`, artID)) {
		t.Error("the story is not in the table of contents")
	}
	// Every link to a file in the book lands on a file and id that exist.
	linkRe := regexp.MustCompile(`(?:href|src)="([a-z0-9-]+\.xhtml)(?:#([^"]+))?"`)
	n := 0
	for name, body := range files {
		for _, m := range linkRe.FindAllStringSubmatch(body, -1) {
			n++
			target, ok := files[m[1]]
			if !ok {
				t.Errorf("%s links to missing %s", name, m[1])
			} else if m[2] != "" && !strings.Contains(target, `id="`+m[2]+`"`) {
				t.Errorf("%s links to %s#%s, which has no such id", name, m[1], m[2])
			}
		}
	}
	if n == 0 {
		t.Error("no links checked")
	}
	if !strings.Contains(stories, fmt.Sprintf(`.xhtml#a%d">Back to`, artID)) {
		t.Error("no way back from the full story")
	}
}

// An e-reader link opens the e-reader page and the e-book without signing
// in, and nothing else; a new link or turning it off stops the old one.
func TestReaderLink(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	anon := e.client()

	if code, _, _ := e.get(anon, "/paper/r/abcd-efgh-ijkm-npqr-stuv/"); code != http.StatusNotFound {
		t.Errorf("a made-up link: %d", code)
	}
	if _, body, _ := e.get(c, "/paper/settings/account"); !strings.Contains(body, "Make an e-reader link") {
		t.Fatal("no way to make a link")
	}
	code, body, _ := e.post(c, "/paper/settings/reader-link", nil)
	m := regexp.MustCompile(`/paper/r/([a-z0-9]{4}(?:-[a-z0-9]{4}){4})/`).FindStringSubmatch(body)
	if code != http.StatusOK || m == nil {
		t.Fatalf("new link %d:\n%s", code, body)
	}
	token := m[1]
	if _, again, _ := e.get(c, "/paper/settings/account"); strings.Contains(again, token) || !strings.Contains(again, "hasn't been opened yet") {
		t.Error("the secret is shown again, or the link's state is missing")
	}

	code, page, _ := e.get(anon, "/paper/r/"+token+"/")
	if code != http.StatusOK || !strings.Contains(page, "Headline A") || strings.Contains(page, "Full version") ||
		!strings.Contains(page, `href="/paper/r/`+token+`/editions/`) {
		t.Fatalf("page through the link %d:\n%s", code, page)
	}
	// Capitals and no dashes, as typed on an e-reader.
	if code, _, _ := e.get(anon, "/paper/r/"+strings.ToUpper(strings.ReplaceAll(token, "-", ""))+"/"); code != http.StatusOK {
		t.Errorf("typed without dashes: %d", code)
	}
	date := page[strings.Index(page, "/editions/")+len("/editions/"):][:10]
	resp, err := anon.Get(e.ts.URL + "/paper/r/" + token + "/editions/" + date + "/epub")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/epub+zip" {
		t.Errorf("e-book through the link: %d", resp.StatusCode)
	}
	// Nothing else opens with it.
	for _, p := range []string{"/paper/r/" + token + "/settings/account", "/paper/r/" + token + "/editions/" + date} {
		if code, _, _ := e.get(anon, p); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", p, code)
		}
	}
	if code, _, _ := e.get(anon, "/paper/"); code != http.StatusSeeOther {
		t.Errorf("the link signed the e-reader in: %d", code)
	}
	if _, acct, _ := e.get(c, "/paper/settings/account"); !strings.Contains(acct, "last opened") {
		t.Error("use not noted")
	}

	// A new link replaces the old.
	_, body, _ = e.post(c, "/paper/settings/reader-link", nil)
	newer := regexp.MustCompile(`/paper/r/([a-z0-9-]{24})/`).FindStringSubmatch(body)
	if newer == nil || newer[1] == token {
		t.Fatal("no new link")
	}
	if code, _, _ := e.get(anon, "/paper/r/"+token+"/"); code != http.StatusNotFound {
		t.Errorf("the replaced link still works: %d", code)
	}
	if code, _, _ := e.get(anon, "/paper/r/"+newer[1]+"/"); code != http.StatusOK {
		t.Errorf("the new link: %d", code)
	}
	// Turning it off stops it.
	e.post(c, "/paper/settings/reader-link/delete", nil)
	if code, _, _ := e.get(anon, "/paper/r/"+newer[1]+"/"); code != http.StatusNotFound {
		t.Errorf("the link works after turning it off: %d", code)
	}
	if _, acct, _ := e.get(c, "/paper/settings/account"); !strings.Contains(acct, "Make an e-reader link") {
		t.Error("turned off, but settings still show a link")
	}
}
