package web

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// gzips keeps the compressors for the next page: each takes about 1 MB.
var gzips = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, gzipLevel); return w }}

// gzipLevel makes pages about 5% bigger than the usual 6 does, for a quarter less work.
const gzipLevel = 4

// tooSmall is a body not worth compressing, when its length is known.
const tooSmall = 1024

// compress sends text to browsers that take it gzipped. Pictures and e-books
// are compressed already and go as they are.
func compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !takesGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		z := &gzipWriter{ResponseWriter: w}
		next.ServeHTTP(z, r)
		// Not deferred: a page cut short by a panic must not look whole.
		if z.gz != nil {
			z.gz.Close()
			gzips.Put(z.gz)
		}
	})
}

func takesGzip(r *http.Request) bool {
	for _, h := range r.Header.Values("Accept-Encoding") {
		for _, e := range strings.Split(h, ",") {
			name, q, _ := strings.Cut(e, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			q = strings.TrimPrefix(strings.ReplaceAll(q, " ", ""), "q=")
			if f, err := strconv.ParseFloat(q, 64); err == nil && f == 0 {
				return false
			}
			return true
		}
	}
	return false
}

func isText(h http.Header) bool {
	t, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	return strings.HasPrefix(t, "text/") || t == "image/svg+xml" || t == "application/javascript"
}

type gzipWriter struct {
	http.ResponseWriter
	gz      *gzip.Writer // nil: as it is
	started bool
}

func (z *gzipWriter) Unwrap() http.ResponseWriter { return z.ResponseWriter }

func (z *gzipWriter) WriteHeader(status int) {
	if !z.started && status >= 200 {
		z.started = true
		h := z.Header()
		if isText(h) {
			n, err := strconv.Atoi(h.Get("Content-Length"))
			whole := status != http.StatusPartialContent && status != http.StatusNoContent && status != http.StatusNotModified
			if whole && h.Get("Content-Encoding") == "" && (err != nil || n >= tooSmall) {
				h.Set("Content-Encoding", "gzip")
				h.Del("Content-Length")
				h.Del("Accept-Ranges") // they'd be of the text before compression
				z.gz = gzips.Get().(*gzip.Writer)
				z.gz.Reset(z.ResponseWriter)
			}
		}
	}
	z.ResponseWriter.WriteHeader(status)
}

func (z *gzipWriter) Write(b []byte) (int, error) {
	if !z.started {
		z.WriteHeader(http.StatusOK)
	}
	if z.gz != nil {
		return z.gz.Write(b)
	}
	return z.ResponseWriter.Write(b)
}
