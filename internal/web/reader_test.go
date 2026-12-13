package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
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
