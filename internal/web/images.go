package web

import (
	"context"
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

// articleImage serves an article's picture through the paper, so the
// reader's browser never contacts the publisher (no tracking, and the
// page's Content-Security-Policy stays "self only"). Only pictures of the
// reader's own articles are fetched: this is not an open proxy. The fetch
// uses the collectors' client, which refuses private network addresses.
func (s *Server) articleImage(w http.ResponseWriter, r *http.Request) {
	if s.ImageClient == nil {
		http.NotFound(w, r)
		return
	}
	u := userFrom(r.Context())
	src, err := s.Store.ArticleImage(r.Context(), u.ID, pathID(r))
	if err != nil || src == "" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/jpeg,image/png,image/gif;q=0.8")
	req.Header.Set("User-Agent", "MorningEdition/0.1 (self-hosted personal newspaper)")
	resp, err := s.ImageClient.Do(req)
	if err != nil {
		s.Log.Debug("article image", "err", err)
		http.Error(w, "picture unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if resp.StatusCode != http.StatusOK || !imageTypes[ct] || resp.ContentLength > maxImage {
		http.Error(w, "picture unavailable", http.StatusBadGateway)
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImage+1))
	if err != nil || len(body) > maxImage {
		http.Error(w, "picture unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	w.Write(body)
}
