package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ai-newspaper/internal/modelhub"
)

// Queued is a local model called through model-hub's GPU queue instead of
// directly. model-hub logs each call as a job by itself, so don't also report
// it with Hub.Track.
type Queued struct {
	Hub      *modelhub.Hub
	Model    string
	Priority string // modelhub.Bulk if empty
	Kind     string // what the job does, for model-hub's log
	Ref      string // what it works on, never its content
	// MaxWait is how long a call may stay queued before it counts as
	// ErrUnavailable; 0 means as long as its context allows.
	MaxWait time.Duration
}

func (q *Queued) Provider() string { return "local" }
func (q *Queued) Name() string     { return q.Model }

func (q *Queued) Generate(ctx context.Context, r Request) (string, error) {
	body := ollamaChat(q.Model, r)
	if r.MaxTokens > 0 {
		body["options"].(map[string]any)["num_predict"] = r.MaxTokens
	}
	raw, err := q.run(ctx, q.Model, "chat", q.Kind, body)
	if err != nil {
		return "", err
	}
	return ollamaReply(raw)
}

// Embed turns texts into vectors with an embedding model, as Ollama.Embed
// does, through the queue. Its job kind is "embed" unless Kind is set.
func (q *Queued) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	kind := q.Kind
	if kind == "" {
		kind = "embed"
	}
	raw, err := q.run(ctx, model, "embed", kind, map[string]any{"model": model, "input": texts, "truncate": true, "keep_alive": KeepAlive})
	if err != nil {
		return nil, err
	}
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
		Error      string      `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("embed: bad reply: %v", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("embed: %s", out.Error)
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embed: %d vectors for %d texts", len(out.Embeddings), len(texts))
	}
	return out.Embeddings, nil
}

func (q *Queued) run(ctx context.Context, model, endpoint, kind string, body map[string]any) (json.RawMessage, error) {
	prio := q.Priority
	if prio == "" {
		prio = modelhub.Bulk
	}
	raw, err := q.Hub.Run(ctx, modelhub.QueueRequest{
		Model: model, Endpoint: endpoint, Priority: prio, Kind: kind, Ref: q.Ref, Body: body, MaxWait: q.MaxWait})
	var qe *modelhub.QueueError
	switch {
	case errors.Is(err, modelhub.ErrQueueUnreachable), errors.Is(err, modelhub.ErrNotRun):
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	case errors.As(err, &qe):
		return nil, &StatusError{"model-hub", qe.Code, qe.Reason}
	case err != nil:
		return nil, err
	}
	return raw, nil
}
