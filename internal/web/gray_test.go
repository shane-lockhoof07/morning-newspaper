package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/url"
	"testing"
	"time"

	"ai-newspaper/internal/gate"
)

// photo is a JPEG-like picture with soft colours.
func photo(w, h int) *image.YCbCr {
	m := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range m.Y {
		m.Y[i] = uint8(60 + (i%m.YStride)*120/m.YStride + r.IntN(9))
	}
	for i := range m.Cb {
		m.Cb[i], m.Cr[i] = uint8(115+i%25), uint8(118+i%20)
	}
	return m
}

// slowGray is the plain way to do what shrinkGray does: a colour at a time.
func slowGray(src image.Image, maxWidth int) *image.Gray {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if sw > maxWidth {
		dw, dh = maxWidth, max(1, sh*maxWidth/sw)
	}
	sum, cnt := make([]uint32, dw*dh), make([]uint32, dw*dh)
	for y := range sh {
		for x := range sw {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := y*dh/sh*dw + x*dw/sw
			sum[i] += ((19595*r+38470*g+7471*bl+1<<15)>>16 + 0xffff - a) >> 8
			cnt[i]++
		}
	}
	dst := image.NewGray(image.Rect(0, 0, dw, dh))
	for i := range sum {
		dst.Pix[i] = uint8(sum[i] / cnt[i])
	}
	return dst
}

func TestShrinkGrayMatchesThePlainWay(t *testing.T) {
	nrgba := image.NewNRGBA(image.Rect(0, 0, 313, 207))
	r := rand.New(rand.NewPCG(3, 4))
	for i := range nrgba.Pix {
		nrgba.Pix[i] = uint8(r.IntN(256))
	}
	deep := image.NewNRGBA64(nrgba.Rect)
	gray := image.NewGray(nrgba.Rect)
	pal := image.NewPaletted(nrgba.Rect, palette.Plan9)
	for y := range 207 {
		for x := range 313 {
			c := nrgba.At(x, y)
			deep.Set(x, y, c)
			gray.Set(x, y, c)
			pal.Set(x, y, c)
		}
	}
	for name, tc := range map[string]struct {
		m   image.Image
		off int // how far a shade may be out
	}{
		"nrgba": {nrgba, 0}, "nrgba64": {deep, 0}, "gray": {gray, 0}, "palette": {pal, 0},
		"part":  {nrgba.SubImage(image.Rect(7, 5, 300, 200)), 0},
		"ycbcr": {photo(313, 207), 1}, "ycbcr part": {photo(313, 207).SubImage(image.Rect(8, 6, 300, 200)), 1},
	} {
		for _, width := range []int{600, 100, 37, 1} {
			got, want := shrinkGray(tc.m, width), slowGray(tc.m, width)
			if got.Rect != want.Rect {
				t.Fatalf("%s at %d: %v, want %v", name, width, got.Rect, want.Rect)
			}
			for i := range want.Pix {
				if d := int(got.Pix[i]) - int(want.Pix[i]); d > tc.off || d < -tc.off {
					t.Fatalf("%s at %d: pixel %d is %d, want %d", name, width, i, got.Pix[i], want.Pix[i])
				}
			}
		}
	}
}

// asKind changes a JPEG's header into another kind's. Only good for judging
// its size, not for decoding.
func asKind(data []byte, marker, sampling byte) []byte {
	data = bytes.Clone(data)
	i := bytes.Index(data, []byte{0xff, 0xc0})
	data[i+1] = marker
	data[i+11] = sampling // of the first component
	return data
}

func TestPicturesTooBigForMemoryAreRefused(t *testing.T) {
	jpg := func(w, h int) []byte {
		var b bytes.Buffer
		jpeg.Encode(&b, image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420), &jpeg.Options{Quality: 1})
		return b.Bytes()
	}
	enc := func(m image.Image) []byte {
		var b bytes.Buffer
		png.Encode(&b, m)
		return b.Bytes()
	}
	small, photo12 := image.Rect(0, 0, 400, 300), jpg(4000, 3000)
	interlaced := enc(image.NewNRGBA(small))
	interlaced[28] = 1
	var g bytes.Buffer
	gif.Encode(&g, image.NewPaletted(small, palette.Plan9), nil)
	for name, tc := range map[string]struct {
		data []byte
		each float64 // bytes for a pixel
	}{
		"photo":                 {photo12, 1.5},
		"progressive":           {asKind(photo12, 0xc2, 0x22), 7.5},
		"progressive, 4:4:4":    {asKind(photo12, 0xc2, 0x11), 15},
		"png":                   {enc(image.NewNRGBA(small)), 4},
		"png, 16-bit":           {enc(image.NewNRGBA64(small)), 8},
		"png, grey":             {enc(image.NewGray(small)), 1},
		"png, palette":          {enc(image.NewPaletted(small, palette.Plan9)), 1},
		"png, interlaced":       {interlaced, 8},
		"gif":                   {g.Bytes(), 2},
		"jpeg without a header": {[]byte{0xff, 0xd8, 0xff}, 20},
	} {
		plain := bytes.Clone(tc.data)
		if name == "png, interlaced" { // its checksum is wrong now
			plain[28] = 0
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(plain))
		if err != nil {
			cfg, format = image.Config{Width: 400, Height: 300, ColorModel: color.YCbCrModel}, "jpeg"
		}
		if got, want := decodeBytes(tc.data, cfg, format), int64(tc.each*float64(cfg.Width*cfg.Height)); got != want {
			t.Errorf("%s: %d bytes, want %d", name, got, want)
		}
	}
	if _, err := grayJPEG(photo12, 600, 255); err != nil {
		t.Errorf("a 12-megapixel photo: %v", err)
	}
	if _, err := grayJPEG(asKind(photo12, 0xc2, 0x11), 600, 255); !errors.Is(err, errTooBig) {
		t.Errorf("one that needs 180 MB: %v", err)
	}
	if _, err := grayJPEG(jpg(9000, 5000), 600, 255); !errors.Is(err, errTooBig) {
		t.Errorf("45 megapixels: %v", err)
	}
}

// With another picture being decoded for too long, both ways to make one
// grey say so.
func TestPicturesSayWhenBusy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.ImageClient = &http.Client{Transport: &pictures{}}
	e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.post(c, "/paper/editions/build", nil)
	e.srv.WaitForJobs()
	e.st.DB.ExecContext(ctx, `UPDATE articles SET image = 'https://img.example/x.png'`)
	var id string
	if err := e.st.DB.QueryRowContext(ctx, `SELECT id FROM articles LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.srv.decoding = gate.New(1, time.Millisecond)
	leave, err := e.srv.decoding.Enter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, h := e.get(c, "/paper/img/"+id+"/bw"); code != http.StatusServiceUnavailable || h.Get("Retry-After") == "" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("while busy: %d %v", code, h)
	}
	if code, _ := upload(t, e, c, "cover", testPNG(t, 100, 100)); code != http.StatusServiceUnavailable {
		t.Errorf("upload while busy: %d", code)
	}
	leave()
	if code, _, _ := e.get(c, "/paper/img/"+id+"/bw"); code != 200 {
		t.Errorf("afterwards: %d", code)
	}
}

func BenchmarkGrayJPEG(b *testing.B) {
	var j, p bytes.Buffer
	jpeg.Encode(&j, photo(1600, 1067), &jpeg.Options{Quality: 82})
	m := image.NewNRGBA(image.Rect(0, 0, 1600, 1067))
	for i := range m.Pix {
		m.Pix[i] = uint8(i / 5000)
	}
	png.Encode(&p, m)
	for name, data := range map[string][]byte{"jpeg": j.Bytes(), "png": p.Bytes()} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := grayJPEG(data, bwWidth, 255); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
