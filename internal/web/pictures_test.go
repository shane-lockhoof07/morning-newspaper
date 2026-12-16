package web

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// upload posts a file as the picture of kind.
func upload(t *testing.T, e *env, c *http.Client, kind string, data []byte) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("picture", "picture.png")
	fw.Write(data)
	mw.Close()
	resp, err := c.Post(e.ts.URL+"/paper/settings/pictures/"+kind, mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A reader's header and cover go on the e-reader page (also through an
// e-reader link) and the cover into the e-book; removing them brings back
// the paper's name in type.
func TestReaderPictures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()

	if code, body := upload(t, e, c, "cover", []byte("not a picture")); code != http.StatusBadRequest || !strings.Contains(body, "can&#39;t read that file") {
		t.Errorf("garbage upload %d", code)
	}
	if code, _ := upload(t, e, c, "poster", testPNG(t, 100, 100)); code != http.StatusNotFound {
		t.Errorf("unknown kind %d", code)
	}
	if code, _ := upload(t, e, c, "masthead", testPNG(t, 1800, 700)); code != http.StatusSeeOther {
		t.Fatalf("masthead upload %d", code)
	}
	if code, _ := upload(t, e, c, "cover", testPNG(t, 832, 1248)); code != http.StatusSeeOther {
		t.Fatalf("cover upload %d", code)
	}
	_, prefs, _ := e.get(c, "/paper/settings/preferences")
	if strings.Count(prefs, `class="picture-preview"`) != 2 || strings.Count(prefs, ">Remove</button>") != 2 {
		t.Errorf("settings don't show both pictures:\n%s", prefs)
	}

	_, page, _ := e.get(c, "/paper/eink/")
	cover := strings.Index(page, `<div class="cover"><img src="/paper/pictures/cover?v=`)
	mast := strings.Index(page, `<img class="masthead" src="/paper/pictures/masthead?v=`)
	if cover < 0 || mast < 0 || cover > mast || strings.Contains(page, `<div class="name">`) {
		t.Fatalf("page doesn't open with the cover, then the header:\n%s", page)
	}
	src := regexp.MustCompile(`src="(/paper/pictures/masthead\?v=\d+)"`).FindStringSubmatch(page)[1]
	resp, err := c.Get(e.ts.URL + src)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("masthead isn't a JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 900 || b.Dy() != 350 {
		t.Errorf("masthead %v, want 900×350", b)
	}
	// The transparent half was white: it should be the page's grey.
	if y := color.GrayModel.Convert(img.At(800, 175)).(color.Gray).Y; y < paperGrey-6 || y > paperGrey+6 {
		t.Errorf("white became %d, want about %d", y, paperGrey)
	}

	// Through an e-reader link, the pictures come through the link.
	_, body, _ := e.post(c, "/paper/settings/reader-link", nil)
	token := regexp.MustCompile(`/paper/r/([a-z0-9-]{24})/`).FindStringSubmatch(body)[1]
	anon := e.client()
	_, page, _ = e.get(anon, "/paper/r/"+token+"/")
	m := regexp.MustCompile(`src="(/paper/r/` + token + `/pictures/cover\?v=\d+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no cover through the link:\n%s", page)
	}
	if code, _, h := e.get(anon, m[1]); code != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Errorf("cover through the link: %d", code)
	}
	if code, _, _ := e.get(anon, "/paper/pictures/cover"); code != http.StatusSeeOther {
		t.Errorf("the cover opened without the link or signing in: %d", code)
	}

	// The e-book has the cover, first, marked for old and new readers.
	date := page[strings.Index(page, "/editions/")+len("/editions/"):][:10]
	resp, _ = c.Get(e.ts.URL + "/paper/editions/" + date + "/epub")
	book, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	z, err := zip.NewReader(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		r, _ := f.Open()
		files[f.Name], _ = io.ReadAll(r)
		r.Close()
	}
	if _, err := jpeg.Decode(bytes.NewReader(files["OEBPS/cover.jpg"])); err != nil {
		t.Errorf("no cover picture in the book: %v", err)
	}
	opf := string(files["OEBPS/content.opf"])
	for _, want := range []string{`properties="cover-image"`, `<meta name="cover" content="cover-image"/>`, `<reference type="cover"`} {
		if !strings.Contains(opf, want) {
			t.Errorf("content.opf lacks %s", want)
		}
	}
	if i := strings.Index(opf, "<spine"); i < 0 || !strings.HasPrefix(strings.TrimSpace(opf[strings.Index(opf[i:], ">")+i+1:]), `<itemref idref="cover"/>`) {
		t.Errorf("the cover isn't the book's first page:\n%s", opf)
	}

	// Removing them brings back the name in type and a book without a cover.
	e.post(c, "/paper/settings/pictures/masthead/delete", nil)
	e.post(c, "/paper/settings/pictures/cover/delete", nil)
	if _, page, _ := e.get(c, "/paper/eink/"); !strings.Contains(page, `<div class="name">The Morning Edition</div>`) || strings.Contains(page, "/pictures/") {
		t.Errorf("pictures still on the page after removing them")
	}
}

// A picture far bigger than a screen is refused before it is decoded.
func TestHugePictureRefused(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 9000, 9000))
	var b bytes.Buffer
	jpeg.Encode(&b, img, &jpeg.Options{Quality: 1})
	if _, err := grayJPEG(b.Bytes(), 600, 255); err == nil {
		t.Error("an 81-megapixel picture was decoded")
	}
}
