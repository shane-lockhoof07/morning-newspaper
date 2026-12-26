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

const (
	// queueWaitMin is the least time a call may stay queued, and all it gets
	// once the queue has failed an earlier reader of the same run.
	queueWaitMin = time.Minute
	// queuedRun is how long a call may take once it has started: model-hub's
	// own limit for a big model.
	queuedRun = 45 * time.Minute
)

// Run is what the readers of one run (the nightly one) share, so that only
// one of them waits long for a queue that isn't moving. Use it from one
// goroutine at a time.
type Run struct{ queueDown bool }

// queueLimits returns how long a queued call may wait to start, and how long
// it may take in all. Both leave part of ctx's time over, so that a stuck
// queue never uses up what the cloud model needs.
func (w *writer) queueLimits(ctx context.Context) (wait, total time.Duration) {
	wait = max(w.opt.QueueWait, queueWaitMin)
	if w.opt.Run != nil && w.opt.Run.queueDown {
		wait = queueWaitMin
	}
	total = wait + queuedRun
	if end, ok := ctx.Deadline(); ok {
		left := time.Until(end)
		wait, total = min(wait, left/3), min(total, left*2/3)
	}
	return wait, total
}

// queueResult notes how a queued call went. If the queue didn't run it in
// time, or can't be reached, the rest of the paper does without the queue:
// each further call would wait just as long. It reports whether that's so.
func (w *writer) queueResult(ctx context.Context, err error) bool {
	down := errors.Is(err, ai.ErrUnavailable)
	if !down && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		down, err = true, fmt.Errorf("%w: model-hub's queue didn't finish in time", ai.ErrUnavailable)
	}
	if down {
		w.localErr = err
	}
	if w.opt.Run != nil && (down || err == nil) {
		w.opt.Run.queueDown = down
	}
	return down
}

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

// job is the model for one call, named for model-hub's job log, that may
// stay queued for up to wait.
func (l *queuedLocal) job(kind, ref string, wait time.Duration) ai.Model {
	q := l.q
	q.Kind, q.Ref, q.MaxWait = kind, ref, wait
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
