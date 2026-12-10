package modelhub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Fake is a model-hub that records what it's told.
type Fake struct {
	mu    sync.Mutex
	Jobs  []map[string]any
	Ends  map[string]map[string]any // by job id
	Token string
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.Token {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	var body map[string]any
	d := json.NewDecoder(r.Body)
	if err := d.Decode(&body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "POST" && r.URL.Path == "/api/jobs":
		f.Jobs = append(f.Jobs, body)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"id": len(f.Jobs)})
	case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/api/jobs/"):
		if f.Ends == nil {
			f.Ends = map[string]map[string]any{}
		}
		f.Ends[strings.TrimPrefix(r.URL.Path, "/api/jobs/")] = body
	default:
		http.NotFound(w, r)
	}
}

func TestTrackReportsJobs(t *testing.T) {
	f := &Fake{Token: "mh_test"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	h := New(srv.URL+"/", "mh_test", nil)
	ctx := context.Background()
	reason := func(error) string { return "model timeout and a very long reason that goes on and on" }

	if err := h.Track(ctx, "paper:u:2026-12-09:news:tech", "write", "ollama", "qwen3.5:4b", reason, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("secret user content")
	if err := h.Track(ctx, "learned-note:u", "learn", "claude", "claude-opus-5-5", reason, func() error { return boom }); err != boom {
		t.Fatalf("run's error not returned: %v", err)
	}
	if len(f.Jobs) != 2 || f.Jobs[0]["state"] != "running" || f.Jobs[0]["kind"] != "write" || f.Jobs[1]["provider"] != "claude" {
		t.Fatalf("jobs %v", f.Jobs)
	}
	if f.Ends["1"]["state"] != "done" || f.Ends["2"]["state"] != "failed" {
		t.Fatalf("ends %v", f.Ends)
	}
	if e := f.Ends["2"]["error"].(string); len(e) > 40 || strings.Contains(e, "secret") {
		t.Errorf("reason %q", e)
	}
}

func TestHubNeverBreaksTheApp(t *testing.T) {
	if New("", "mh_x", nil) != nil || New("http://x", "", nil) != nil {
		t.Error("a hub without URL or token should be off")
	}
	var off *Hub
	ran := false
	off.Track(context.Background(), "r", "write", "ollama", "m", nil, func() error { ran = true; return nil })
	if !ran {
		t.Error("nil hub didn't run the job")
	}
	// A hub that's down, or refuses the token: the job still runs and its
	// result is unchanged.
	srv := httptest.NewServer(&Fake{Token: "right"})
	for _, url := range []string{"http://127.0.0.1:1", srv.URL} {
		h := New(url, "wrong", nil)
		ran = false
		if err := h.Track(context.Background(), "r", "write", "ollama", "m", nil, func() error { ran = true; return nil }); err != nil || !ran {
			t.Errorf("%s: err %v ran %v", url, err, ran)
		}
	}
	srv.Close()
}
