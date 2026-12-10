// Package modelhub reports the paper's AI jobs to a model-hub server, a
// household dashboard of what the home's AI models are doing. It's optional:
// with no URL or token, nothing is reported.
//
// model-hub must never break the paper. Every call is best effort, with a
// short timeout; failures are logged and the model call goes on regardless.
package modelhub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Hub is a model-hub server. A nil *Hub reports nothing.
type Hub struct {
	URL   string // e.g. http://api.model-hub.svc.cluster.local:8080
	Token string // "mh_…", from model-hub client-add <app> --role app
	HTTP  *http.Client
	Log   *slog.Logger
}

// New returns a Hub, or nil when url or token is empty.
func New(url, token string, log *slog.Logger) *Hub {
	url, token = strings.TrimRight(strings.TrimSpace(url), "/"), strings.TrimSpace(token)
	if url == "" || token == "" {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &Hub{URL: url, Token: token, HTTP: &http.Client{Timeout: 3 * time.Second}, Log: log}
}

func (h *Hub) call(ctx context.Context, method, path string, in, out any) error {
	b, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, method, h.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("model-hub %s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(out)
	}
	return nil
}

// Track reports run as a job: started before, done or failed after. ref
// names what the job worked on (never its content); kind is what it does
// ("write", "embed", "learn"); provider is "ollama" or "claude". reason
// turns run's error into a short reason with no user content. run's error
// is returned as it is; model-hub's own errors are only logged.
func (h *Hub) Track(ctx context.Context, ref, kind, provider, model string, reason func(error) string, run func() error) error {
	if h == nil {
		return run()
	}
	var job struct {
		ID int64 `json:"id"`
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	err := h.call(sctx, http.MethodPost, "/api/jobs", map[string]any{"ref": clip(ref, 200), "kind": kind,
		"provider": provider, "model": clip(model, 100), "state": "running"}, &job)
	cancel()
	if err != nil {
		h.Log.Warn("model-hub: job not reported", "err", err)
	}
	runErr := run()
	if job.ID != 0 {
		upd := map[string]any{"state": "done"}
		if runErr != nil {
			upd = map[string]any{"state": "failed", "error": clip(reason(runErr), 40)}
		}
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if err := h.call(fctx, http.MethodPatch, fmt.Sprintf("/api/jobs/%d", job.ID), upd, nil); err != nil {
			h.Log.Warn("model-hub: job not finished", "job", job.ID, "err", err)
		}
		cancel()
	}
	return runErr
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
