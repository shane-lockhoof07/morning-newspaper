package modelhub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// The GPU queue: model-hub runs local model calls on the GPU machine one at a
// time, wakes it when it's asleep, and logs each call as a job by itself. So a
// call made with Run must not also be reported with Track.

// Priorities of a queued request.
const (
	Interactive = "interactive" // a person is waiting
	Bulk        = "bulk"        // whenever
)

// QueueRequest is one model call for the queue.
type QueueRequest struct {
	Model    string `json:"model"`
	Endpoint string `json:"endpoint"` // "chat", "generate" or "embed"
	Priority string `json:"priority"`
	Kind     string `json:"kind"` // what the job does, for the job log
	Ref      string `json:"ref"`  // what it works on, never its content
	Body     any    `json:"body"` // the request as Ollama takes it

	// MaxWait is how long the request may stay queued before Run withdraws
	// it and returns ErrNotRun; 0 means as long as ctx allows. A request that
	// has started is always left to finish.
	MaxWait time.Duration `json:"-"`
}

// ErrNotRun means the queue didn't start the request within MaxWait.
var ErrNotRun = errors.New("model-hub's queue didn't get to it in time")

// ErrQueueUnreachable means model-hub itself didn't answer.
var ErrQueueUnreachable = errors.New("model-hub not reachable")

// QueueError is a request that model-hub refused, or that failed in the queue.
type QueueError struct {
	Code   int    // HTTP status, of model-hub or of the model server; 0 if none
	Reason string // model-hub's short reason
}

func (e *QueueError) Error() string {
	if e.Code == 0 {
		return "model-hub queue: " + e.Reason
	}
	return fmt.Sprintf("model-hub queue: %s (HTTP %d)", e.Reason, e.Code)
}

var (
	dialGiveUp = time.Minute      // to connect at all
	pollWait   = 60 * time.Second // how long model-hub holds each poll
	pollPause  = 5 * time.Second  // between polls that failed
	pollGiveUp = 5 * time.Minute  // model-hub may restart; it keeps its queue
)

// Run queues a model call, waits for it and returns the model server's reply.
// It waits as long as ctx allows: the queue may be busy, or waking the GPU
// machine. If ctx ends first, a request that hasn't started is withdrawn.
func (h *Hub) Run(ctx context.Context, r QueueRequest) (json.RawMessage, error) {
	if h == nil {
		return nil, errors.New("model-hub is not set up")
	}
	r.Ref = clip(r.Ref, 200)
	var st struct {
		ID         int64           `json:"id"`
		State      string          `json:"state"`
		Error      string          `json:"error"`
		StatusCode int             `json:"status_code"`
		Result     json.RawMessage `json:"result"`
		ResultGone bool            `json:"result_gone"`
	}
	// Never connected means nothing was queued, so it's safe to try again. A
	// new pod is refused for its first seconds, until k3s applies its network
	// policies.
	for start := time.Now(); ; {
		err := h.queueCall(ctx, 30*time.Second, http.MethodPost, "/api/requests", r, &st)
		if err == nil {
			break
		}
		var op *net.OpError
		if !errors.As(err, &op) || op.Op != "dial" || time.Since(start) > dialGiveUp {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(pollPause):
		}
	}
	if st.ID == 0 {
		return nil, &QueueError{Reason: "no request id in the reply"}
	}
	path := fmt.Sprintf("/api/requests/%d", st.ID)
	queuedAt := time.Now()
	lastOK := queuedAt
	for {
		switch st.State {
		case "done":
			if st.ResultGone || len(st.Result) == 0 {
				return nil, &QueueError{Reason: "the result is gone"}
			}
			return st.Result, nil
		case "failed", "canceled":
			return nil, &QueueError{Code: st.StatusCode, Reason: st.State + ": " + st.Error}
		}
		hold := pollWait
		if r.MaxWait > 0 && st.State == "queued" {
			if left := r.MaxWait - time.Since(queuedAt); left > 0 {
				hold = min(hold, max(left, time.Second))
			} else {
				err := h.queueCall(ctx, 30*time.Second, http.MethodDelete, path, nil, nil)
				var qe *QueueError
				if !errors.As(err, &qe) || qe.Code != http.StatusConflict {
					if err != nil {
						h.Log.Info("model-hub: request not withdrawn", "request", st.ID, "err", err)
					}
					return nil, ErrNotRun
				}
				// 409: it has just started, so wait for it after all.
			}
		}
		poll := fmt.Sprintf("%s?wait=%d", path, int(hold.Seconds()))
		err := h.queueCall(ctx, hold+30*time.Second, http.MethodGet, poll, nil, &st)
		if ctx.Err() != nil {
			dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			// 409 once it has started; it then finishes on its own.
			if err := h.queueCall(dctx, 3*time.Second, http.MethodDelete, path, nil, nil); err != nil {
				h.Log.Info("model-hub: request not withdrawn", "request", st.ID, "err", err)
			}
			return nil, ctx.Err()
		}
		if err == nil {
			lastOK = time.Now()
			continue
		}
		var qe *QueueError
		if errors.As(err, &qe) && qe.Code < 500 || time.Since(lastOK) > pollGiveUp {
			return nil, err
		}
		h.Log.Warn("model-hub: poll failed, trying again", "request", st.ID, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(pollPause):
		}
	}
}

func (h *Hub) queueCall(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Not h.HTTP: its short timeout is for reports, and a poll is held open.
	resp, err := (&http.Client{Transport: h.HTTP.Transport}).Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrQueueUnreachable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrQueueUnreachable, err)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Error == "" {
			e.Error = method + " refused"
		}
		return &QueueError{Code: resp.StatusCode, Reason: clip(e.Error, 200)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &QueueError{Code: resp.StatusCode, Reason: "unreadable reply"}
	}
	return nil
}
