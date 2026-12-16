package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif" // decoders for the black-and-white pictures
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxImage caps a picture the paper passes on.
const maxImage = 8 << 20

// imageTypes are the picture formats passed on. SVG is not: it can carry
// scripts.
var imageTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true, "image/avif": true}

var errNoPicture = errors.New("picture unavailable")

// fetchImage gets the picture of one of the reader's own articles: this is
// not an open proxy. The fetch uses the collectors' client, which refuses
// private network addresses. accept says which formats to ask for.
func (s *Server) fetchImage(ctx context.Context, userID string, articleID int64, accept string) (body []byte, contentType string, err error) {
	if s.ImageClient == nil {
		return nil, "", errNoPicture
	}
	src, err := s.Store.ArticleImage(ctx, userID, articleID)
	if err != nil || src == "" {
		return nil, "", errNoPicture
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, "", errNoPicture
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "MorningEdition/0.1 (self-hosted personal newspaper)")
	resp, err := s.ImageClient.Do(req)
	if err != nil {
		s.Log.Debug("article image", "err", err)
		return nil, "", errNoPicture
	}
	defer resp.Body.Close()
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if resp.StatusCode != http.StatusOK || !imageTypes[ct] || resp.ContentLength > maxImage {
		return nil, "", errNoPicture
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxImage+1))
	if err != nil || len(body) > maxImage {
		return nil, "", errNoPicture
	}
	return body, ct, nil
}

// articleImage serves an article's picture through the paper, so the
// reader's browser never contacts the publisher (no tracking, and the
// page's Content-Security-Policy stays "self only").
func (s *Server) articleImage(w http.ResponseWriter, r *http.Request) {
	body, ct, err := s.fetchImage(r.Context(), userFrom(r.Context()).ID, pathID(r),
		"image/avif,image/webp,image/jpeg,image/png,image/gif;q=0.8")
	if err != nil {
		s.noPicture(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	w.Write(body)
}

// bwWidth is the widest a black-and-white picture is made: an e-reader's
// screen, portrait.
const bwWidth = 600

// maxPixels refuses pictures too big to decode safely on a small server.
const maxPixels = 40_000_000

// articleImageBW serves an article's picture in shades of grey, at most
// bwWidth wide, as a small JPEG: for the e-reader page, whose old browsers
// can't turn pictures grey or shrink them well themselves. Formats Go can't
// read (WebP, AVIF) aren't asked for; a picture only offered in one is left
// out.
func (s *Server) articleImageBW(w http.ResponseWriter, r *http.Request) {
	body, _, err := s.fetchImage(r.Context(), userFrom(r.Context()).ID, pathID(r), "image/jpeg,image/png,image/gif;q=0.8")
	if err != nil {
		s.noPicture(w, r)
		return
	}
	out, err := grayJPEG(body, bwWidth, 255)
	if err != nil {
		s.Log.Debug("black-and-white picture", "article", pathID(r), "err", err)
		s.noPicture(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	w.Write(out)
}

func (s *Server) noPicture(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "picture unavailable", http.StatusBadGateway)
}

// grayJPEG decodes a picture and returns it in shades of grey, scaled down
// to at most maxWidth wide by averaging (never up), as a JPEG. paper is the
// grey its white becomes (255 keeps white), so a picture without a frame
// can sit on the page's own paper colour.
func grayJPEG(data []byte, maxWidth int, paper uint8) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, errors.New("picture too big or empty")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if sw > maxWidth {
		dw, dh = maxWidth, max(1, sh*maxWidth/sw)
	}
	// Sum each source pixel's luminance into the destination pixel it falls
	// in, then divide: an area average, so fine detail doesn't shimmer.
	sum := make([]uint32, dw*dh)
	cnt := make([]uint32, dw*dh)
	for y := 0; y < sh; y++ {
		row := (y * dh / sh) * dw
		for x := 0; x < sw; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA() // 16-bit, alpha-premultiplied
			// ITU-R BT.601 luma, the weights image/color's Gray model uses;
			// transparent parts show white, like the page.
			l := ((19595*r+38470*g+7471*bl+1<<15)>>16 + 0xffff - a) >> 8
			i := row + x*dw/sw
			sum[i] += l
			cnt[i]++
		}
	}
	dst := image.NewGray(image.Rect(0, 0, dw, dh))
	for i := range sum {
		if cnt[i] > 0 {
			dst.Pix[i] = uint8(sum[i] / cnt[i] * uint32(paper) / 255)
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 75}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
