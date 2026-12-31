package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// raw asks for a page as a browser does, without undoing the compression.
func (e *env) raw(c *http.Client, path, accept string, hdr ...string) (*http.Response, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	req.Header.Set("Accept-Encoding", accept) // set by hand, Go leaves the body alone
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, b
}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPagesAreCompressedForThoseWhoTakeIt(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, true)
	c := e.login("alice")
	for _, path := range []string{"/paper/", "/paper/settings/interests", "/paper/static/style.css"} {
		plain, want := e.raw(c, path, "identity")
		if plain.StatusCode != 200 || plain.Header.Get("Content-Encoding") != "" {
			t.Fatalf("%s: %d %v", path, plain.StatusCode, plain.Header)
		}
		for _, accept := range []string{"gzip, deflate, br", "br;q=1.0, GZIP;q=0.5"} {
			resp, b := e.raw(c, path, accept)
			if resp.Header.Get("Content-Encoding") != "gzip" || resp.ContentLength == int64(len(want)) || len(b) >= len(want) {
				t.Errorf("%s for %q: %d bytes of %d, %v", path, accept, len(b), len(want), resp.Header)
				continue
			}
			if gunzip(t, b) != string(want) {
				t.Errorf("%s came out different", path)
			}
		}
		if resp, _ := e.raw(c, path, "gzip;q=0, br"); resp.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s: compressed for a browser that refuses it", path)
		}
	}
	// A part of a file, and what is small or compressed already, go as they are.
	if resp, b := e.raw(c, "/paper/static/style.css", "gzip", "Range", "bytes=0-99"); resp.StatusCode != http.StatusPartialContent || len(b) != 100 || resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("a range: %d, %d bytes, %v", resp.StatusCode, len(b), resp.Header)
	}
	for _, path := range []string{"/paper/static/favicon.svg", "/paper/static/apple-touch-icon.png"} {
		if resp, _ := e.raw(c, path, "gzip"); resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "" || resp.ContentLength <= 0 {
			t.Errorf("%s: %d %v", path, resp.StatusCode, resp.Header)
		}
	}
}

// A page that breaks off must not look finished.
func TestABrokenOffPageIsNotFinished(t *testing.T) {
	ts := httptest.NewServer(compress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, strings.Repeat("half a page ", 20000))
		panic(http.ErrAbortHandler)
	})))
	defer ts.Close()
	resp, err := http.Get(ts.URL)
	if err == nil {
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
	}
	if err == nil {
		t.Error("half a page arrived as a whole one")
	}
}

func TestBrowsersKeepStaticFilesUntilTheyChange(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	e.st.CreateUser(context.Background(), "alice", "", pw, true)
	_, page, _ := e.get(c, "/paper/login")
	css := regexp.MustCompile(`href="(/paper/static/style\.css\?v=[0-9a-f]+)"`).FindStringSubmatch(page)
	if css == nil {
		t.Fatalf("no style sheet:\n%s", page)
	}
	for path, want := range map[string]string{
		css[1]:                                "public, max-age=31536000, immutable",
		"/paper/static/style.css?v=000000000": "no-store", // from before an update
		"/paper/static/favicon.svg":           "public, max-age=86400",
		"/paper/login":                        "no-store",
	} {
		code, _, h := e.get(c, path)
		if code != 200 || h.Get("Cache-Control") != want {
			t.Errorf("%s: %d %q, want %q", path, code, h.Get("Cache-Control"), want)
		}
	}
	if code, _, h := e.get(c, "/paper/static/nothing.css"); code != 404 || strings.Contains(h.Get("Cache-Control"), "max-age") {
		t.Errorf("a file that isn't there: %d %v", code, h)
	}
}

func BenchmarkCompress(b *testing.B) {
	page := []byte(strings.Repeat("<p>The council said on Tuesday that the bridge stays open.</p>\n<p class=\"by\">Herald</p>", 3000))
	h := compress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write(page)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	b.ReportAllocs()
	b.SetBytes(int64(len(page)))
	for b.Loop() {
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
}
