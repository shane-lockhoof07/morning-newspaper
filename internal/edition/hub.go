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

// Every model call is reported to model-hub (when Builder.Hub is set) as a
// job. Its ref names the paper section or note it worked on, never the
// content, and a failure's reason is a short phrase with no user content.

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
// rules). A fast model stays loaded for ai.KeepAlive.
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
