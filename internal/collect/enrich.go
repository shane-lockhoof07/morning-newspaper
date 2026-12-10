package collect

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"ai-newspaper/internal/store"
)

// Reader fetches the full text and lead image of newly collected stories
// from their own pages, so the AI summarises the story rather than its
// headline. A story is tried once; a page that can't be read keeps the
// feed's own summary.
type Reader struct {
	Client    *http.Client
	Log       *slog.Logger
	Parallel  int           // pages fetched at once
	PerSource int           // newest stories read per source per run
	MaxAge    time.Duration // stories older than this aren't worth reading
	Timeout   time.Duration // per page
}

// NewReader returns a Reader with the defaults used overnight.
func NewReader(client *http.Client, log *slog.Logger) *Reader {
	return &Reader{Client: client, Log: log, Parallel: 4, PerSource: 15, MaxAge: 36 * time.Hour, Timeout: 20 * time.Second}
}

// fullEnough is a feed summary long enough to be the story itself.
const fullEnough = 1500

// Run reads the untried stories of these sources.
func (rd *Reader) Run(ctx context.Context, st *store.Store, sourceIDs []int64) (read, failed int) {
	todo, err := st.ItemsNeedingText(ctx, sourceIDs, time.Now().Add(-rd.MaxAge), rd.PerSource)
	if err != nil {
		rd.Log.Error("stories to read", "err", err)
		return 0, 0
	}
	var mu sync.Mutex
	sem := make(chan struct{}, max(1, rd.Parallel))
	var wg sync.WaitGroup
	for _, t := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			status, text, image := rd.read(ctx, t)
			if image == "" {
				image = t.Image
			}
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := st.SaveItemText(sctx, t.ID, status, text, image); err != nil {
				rd.Log.Error("save story text", "item", t.ID, "err", err)
			}
			mu.Lock()
			if status == "ok" {
				read++
			} else if status == "failed" {
				failed++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(todo) > 0 {
		rd.Log.Info("read stories", "tried", len(todo), "read", read, "failed", failed)
	}
	return read, failed
}

func (rd *Reader) read(ctx context.Context, t store.TextTodo) (status, text, image string) {
	if t.BodyLen >= fullEnough {
		return "feed", "", ""
	}
	if t.URL == "" {
		return "failed", "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, rd.Timeout)
	defer cancel()
	page, err := get(ctx, rd.Client, t.URL, "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	if err != nil {
		rd.Log.Debug("read story", "url", t.URL, "err", err)
		return "failed", "", ""
	}
	a := ExtractArticle(page, t.URL)
	if len(a.Text) < MinArticleText {
		// Not readable (paywall, or the text is built by scripts): the
		// page's own one-line description still beats a bare headline.
		if len(a.Description) > t.BodyLen {
			return "failed", a.Description, a.Image
		}
		return "failed", "", a.Image
	}
	return "ok", a.Text, a.Image
}
