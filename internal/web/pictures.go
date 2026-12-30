package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"ai-newspaper/internal/gate"
	"ai-newspaper/internal/store"
)

// A reader's own pictures: a header across the top of the e-reader page
// and a cover (the first thing on that page, and the EPUB's cover). The
// upload is kept as a grey JPEG, sized for e-readers, with its white turned
// the page's paper grey so it sits on the page without a box around it.

// pictureWidths are the widest each picture is kept: the e-reader page's
// column for the header, a portrait e-reader screen for the cover.
var pictureWidths = map[string]int{"masthead": 900, "cover": 600}

// paperGrey is the e-reader page's background (eink.css): the white of a
// reader's pictures becomes it.
const paperGrey = 0xf0

// maxUpload caps a picture upload; the paper keeps far less.
const maxUpload = 12 << 20

func (s *Server) uploadPicture(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	width, ok := pictureWidths[kind]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseMultipartForm(maxUpload + 1<<20); err != nil {
		s.renderSettings(w, r, "preferences", http.StatusBadRequest, "That file is too big. Use a picture under 12 MB.", nil)
		return
	}
	f, _, err := r.FormFile("picture")
	if err != nil {
		s.renderSettings(w, r, "preferences", http.StatusBadRequest, "Choose a picture first.", nil)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxUpload+1))
	if err != nil || len(data) > maxUpload {
		s.renderSettings(w, r, "preferences", http.StatusBadRequest, "That file is too big. Use a picture under 12 MB.", nil)
		return
	}
	out, err := s.grayPicture(r.Context(), data, width, paperGrey)
	switch {
	case errors.Is(err, gate.ErrBusy):
		w.Header().Set("Retry-After", "10")
		s.renderSettings(w, r, "preferences", http.StatusServiceUnavailable, "The server is busy with other pictures. Try again in a moment.", nil)
		return
	case errors.Is(err, errTooBig):
		s.renderSettings(w, r, "preferences", http.StatusBadRequest,
			"That picture has too many pixels for the paper to work with. Save it smaller, such as 2000 pixels wide, and try again.", nil)
		return
	case err != nil:
		s.renderSettings(w, r, "preferences", http.StatusBadRequest,
			"The paper can't read that file. Use a JPEG, PNG or GIF picture.", nil)
		return
	}
	s.afterPost(w, r, "preferences", "picture", s.Store.SavePicture(r.Context(), userFrom(r.Context()).ID, kind, out))
}

func (s *Server) deletePicture(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if _, ok := pictureWidths[kind]; !ok {
		http.NotFound(w, r)
		return
	}
	s.afterPost(w, r, "preferences", "removed", s.Store.DeletePicture(r.Context(), userFrom(r.Context()).ID, kind))
}

// servePicture serves the reader's picture. Its address carries the time it
// was set, so it can be kept for long and a new one is fetched at once.
func (s *Server) servePicture(w http.ResponseWriter, r *http.Request) {
	data, _, err := s.Store.Picture(r.Context(), userFrom(r.Context()).ID, r.PathValue("kind"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(data)
}

// pictureURLs gives the addresses of the reader's pictures by kind, under
// prefix (signed in: Base; through an e-reader link: Base/r/<link>).
func pictureURLs(prefix string, times map[string]time.Time) map[string]string {
	out := map[string]string{}
	for kind, t := range times {
		out[kind] = fmt.Sprintf("%s/pictures/%s?v=%d", prefix, kind, t.UnixMilli())
	}
	return out
}
