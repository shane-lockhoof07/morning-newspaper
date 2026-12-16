package web

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// testPNG is w×h, red on the left half, transparent on the right.
func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w/2; x++ {
			img.Set(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func TestGrayJPEG(t *testing.T) {
	out, err := grayJPEG(testPNG(t, 1200, 800), 600, 255)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 600 || b.Dy() != 400 {
		t.Fatalf("size %v, want 600×400", b)
	}
	if _, ok := img.(*image.Gray); !ok {
		t.Errorf("not grey: %T", img)
	}
	red := color.GrayModel.Convert(img.At(100, 200)).(color.Gray).Y
	clear := color.GrayModel.Convert(img.At(500, 200)).(color.Gray).Y
	if red < 60 || red > 90 || clear < 245 {
		t.Errorf("red came out %d (want about 76), transparent %d (want white)", red, clear)
	}
	// A small picture isn't blown up.
	out, _ = grayJPEG(testPNG(t, 200, 100), 600, 255)
	if img, _ := jpeg.Decode(bytes.NewReader(out)); img == nil || img.Bounds().Dx() != 200 {
		t.Error("a small picture was resized")
	}
	if _, err := grayJPEG([]byte("not a picture"), 600, 255); err == nil {
		t.Error("garbage decoded")
	}
}

// pictures answers every request with a PNG, and notes what was asked for.
type pictures struct{ accept []string }

func (p *pictures) RoundTrip(r *http.Request) (*http.Response, error) {
	p.accept = append(p.accept, r.Header.Get("Accept"))
	var b bytes.Buffer
	png.Encode(&b, image.NewGray(image.Rect(0, 0, 800, 400)))
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}},
		Body: io.NopCloser(&b), ContentLength: int64(b.Len()), Request: r}, nil
}

// The e-reader page shows each news section's first picture in grey,
// signed in or through an e-reader link; the e-book has none.
func TestEreaderPictures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pics := &pictures{}
	e.srv.ImageClient = &http.Client{Transport: pics}
	e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	if _, err := e.st.DB.ExecContext(ctx, `UPDATE articles SET image = 'https://img.example/' || id || '.png'`); err != nil {
		t.Fatal(err)
	}

	_, page, _ := e.get(c, "/paper/eink/")
	m := regexp.MustCompile(`<img src="/paper/img/(\d+)/bw"`).FindAllStringSubmatch(page, -1)
	if len(m) != 1 {
		t.Fatalf("want one picture for the one news section, got %d:\n%s", len(m), page)
	}
	resp, err := c.Get(e.ts.URL + "/paper/img/" + m[0][1] + "/bw")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("picture %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if img, err := jpeg.Decode(bytes.NewReader(body)); err != nil || img.Bounds().Dx() != 600 {
		t.Errorf("picture not a 600-wide JPEG: %v", err)
	}
	if a := pics.accept[len(pics.accept)-1]; strings.Contains(a, "webp") || strings.Contains(a, "avif") {
		t.Errorf("asked for formats it can't read: %s", a)
	}

	// Through an e-reader link the pictures come through the link.
	_, body2, _ := e.post(c, "/paper/settings/reader-link", nil)
	token := regexp.MustCompile(`/paper/r/([a-z0-9-]{24})/`).FindStringSubmatch(body2)[1]
	anon := e.client()
	_, page, _ = e.get(anon, "/paper/r/"+token+"/")
	src := "/paper/r/" + token + "/img/" + m[0][1]
	if !strings.Contains(page, `<img src="`+src+`"`) {
		t.Fatalf("no picture through the link:\n%s", page)
	}
	if code, _, h := e.get(anon, src); code != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Errorf("picture through the link: %d", code)
	}
	if code, _, _ := e.get(anon, "/paper/img/"+m[0][1]); code != http.StatusSeeOther {
		t.Errorf("the colour picture opened without signing in: %d", code)
	}
	// Someone else's article's picture isn't served through this link.
	if code, _, _ := e.get(anon, "/paper/r/"+token+"/img/999999"); code == 200 {
		t.Error("a picture of no article of hers was served")
	}

	// The e-book has no pictures.
	date := page[strings.Index(page, "/editions/")+len("/editions/"):][:10]
	resp, _ = c.Get(e.ts.URL + "/paper/editions/" + date + "/epub")
	book, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	z, err := zip.NewReader(bytes.NewReader(book), int64(len(book)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		if bytes.Contains(b, []byte("<img")) {
			t.Errorf("%s has a picture", f.Name)
		}
	}
}
