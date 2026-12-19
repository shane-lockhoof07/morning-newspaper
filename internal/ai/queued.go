package ai

import (
	"context"
	"errors"
	"fmt"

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
}

func (q *Queued) Provider() string { return "local" }
func (q *Queued) Name() string     { return q.Model }

func (q *Queued) Generate(ctx context.Context, r Request) (string, error) {
	body := ollamaChat(q.Model, r)
	if r.MaxTokens > 0 {
		body["options"].(map[string]any)["num_predict"] = r.MaxTokens
	}
	prio := q.Priority
	if prio == "" {
		prio = modelhub.Bulk
	}
	raw, err := q.Hub.Run(ctx, modelhub.QueueRequest{
		Model: q.Model, Endpoint: "chat", Priority: prio, Kind: q.Kind, Ref: q.Ref, Body: body})
	var qe *modelhub.QueueError
	switch {
	case errors.Is(err, modelhub.ErrQueueUnreachable):
		return "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	case errors.As(err, &qe):
		return "", &StatusError{"model-hub", qe.Code, qe.Reason}
	case err != nil:
		return "", err
	}
	return ollamaReply(raw)
}
