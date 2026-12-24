package edition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-newspaper/internal/ai"
	"ai-newspaper/internal/store"
)

// With model-hub set up (Builder.Hub), every local model call (writing and
// embeddings) goes through its GPU queue, at bulk priority, and model-hub
// logs each as a job by itself. Every other model call (the cloud's, or the
// local model's when there's no queue) is reported to it with Hub.Track. A
// job's ref names the paper section or note it worked on, never the content,
// and a failure's reason is a short phrase with no user content.

// queuedLimit is how long one queued call may take, waiting included: the
// queue may be finishing another model's run (up to 30 minutes in
// model-hub) or waking the GPU machine before this one starts.
const queuedLimit = 45 * time.Minute

// queuedLocal is the reader's own model through model-hub's GPU queue.
type queuedLocal struct{ q ai.Queued }

func (l *queuedLocal) Provider() string { return l.q.Provider() }
func (l *queuedLocal) Name() string     { return l.q.Name() }
func (l *queuedLocal) Generate(ctx context.Context, r ai.Request) (string, error) {
	return l.q.Generate(ctx, r)
}

// WaitUntilUp has nothing to wait for: model-hub wakes the GPU machine for
// a queued call, and a call waits in the queue until then.
func (l *queuedLocal) WaitUntilUp(context.Context, time.Duration) error { return nil }

// job is the model for one call, named for model-hub's job log.
func (l *queuedLocal) job(kind, ref string) ai.Model {
	q := l.q
	q.Kind, q.Ref = kind, ref
	return &q
}

// errBadReply marks a reply the model gave that wasn't the JSON asked for.
var errBadReply = errors.New("bad reply from model")

func hubProvider(m ai.Model) string {
	if m.Provider() == "cloud" {
		return "claude"
	}
	return "ollama"
}

// jobReason is a failed model call's reason for model-hub: at most about 40
// characters and never anything from the request or the reply.
func jobReason(err error) string {
	var se *ai.StatusError
	switch {
	case errors.Is(err, errBadReply):
		return "bad JSON from model"
	case errors.Is(err, context.DeadlineExceeded):
		return "model timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, ai.ErrUnavailable):
		return "model server unreachable"
	case errors.As(err, &se):
		switch se.Code {
		case 429:
			return "rate limited"
		case 401, 403:
			return "API key rejected"
		case 404:
			return "model not found"
		case 503, 529:
			return "model overloaded"
		}
		return fmt.Sprintf("%s HTTP %d", strings.TrimSuffix(se.Who, " model"), se.Code)
	}
	return "model error"
}

// sectionRef names one section of one paper for model-hub.
func (w *writer) sectionRef(kind string) string {
	return "paper:" + w.userID + ":" + w.date + ":" + kind
}

// prefetchEmbeddings embeds every section's candidates in one batch before
// any writing, so the embedding model and the writing model each get one
// turn on the GPU instead of alternating section by section.
func (w *writer) prefetchEmbeddings(ctx context.Context, todo []store.Section) {
	if w.embedder == nil || w.embedModel == "" || len(w.taste.Liked)+len(w.taste.Disliked) < 3 {
		return
	}
	var cands []store.DigestItem
	for _, sec := range todo {
		if sec.Kind == "briefing" || sec.Kind == "mail" {
			continue
		}
		items, err := w.b.Store.ItemsByIDs(ctx, w.userID, int64s(sec.Content["candidates"]))
		if err == nil {
			cands = append(cands, items...)
		}
	}
	if len(cands) == 0 {
		return
	}
	if _, err := w.similarity(ctx, cands); err != nil {
		w.b.log().Info("embeddings not prefetched", "err", err)
	}
}

// BigModel is the size above which a loaded model counts as big: more than
// fits on the household's 8 GB GPU.
const BigModel = 7 << 30

// ReleaseBigModel unloads the writing model at the end of the overnight run
// if it's a big one, so it doesn't hold the GPU into the morning (model-hub's
// rules). A fast model stays loaded for ai.KeepAlive. Through model-hub's
// queue there is nothing to do: model-hub unloads big models itself.
func (b *Builder) ReleaseBigModel(ctx context.Context) {
	m, err := b.models(ctx)
	if err != nil {
		return
	}
	o, ok := m.Local.(*ai.Ollama)
	if !ok {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if released, err := o.Release(rctx, BigModel); err != nil {
		b.log().Info("model not released", "err", err)
	} else if released {
		b.log().Info("big model released from the GPU", "model", o.Model)
	}
}
