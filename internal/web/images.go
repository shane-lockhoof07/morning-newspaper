package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/gate"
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

// articleImageBW serves an article's picture in shades of grey, at most
// bwWidth wide, as a small JPEG: for the e-reader page, whose old browsers
// can't turn pictures grey or shrink them well themselves. Formats Go can't
// read (WebP, AVIF) aren't asked for; a picture only offered in one is left
// out.
func (s *Server) articleImageBW(w http.ResponseWriter, r *http.Request) {
	out, err := s.grayArticle(r.Context(), userFrom(r.Context()).ID, pathID(r))
	if errors.Is(err, gate.ErrBusy) {
		w.Header().Set("Retry-After", "10")
		http.Error(w, "busy with other pictures", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		s.Log.Debug("black-and-white picture", "article", pathID(r), "err", err)
		s.noPicture(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	w.Write(out)
}

// grayArticle fetches an article's picture and makes it grey. A page asks for
// all its pictures together, so only a few are held in memory at a time.
func (s *Server) grayArticle(ctx context.Context, userID string, articleID int64) ([]byte, error) {
	leave, err := s.grayFetches.Enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	body, _, err := s.fetchImage(ctx, userID, articleID, "image/jpeg,image/png,image/gif;q=0.8")
	if err != nil {
		return nil, err
	}
	return s.grayPicture(ctx, body, bwWidth, 255)
}

func (s *Server) noPicture(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "picture unavailable", http.StatusBadGateway)
}
