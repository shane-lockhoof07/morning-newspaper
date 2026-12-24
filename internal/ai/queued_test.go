package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ai-newspaper/internal/modelhub"
)

func TestQueuedModel(t *testing.T) {
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(202)
		w.Write([]byte(`{"id":1,"state":"done","result":{"message":{"content":"hello"}}}`))
	}))
	defer srv.Close()
	q := &Queued{Hub: modelhub.New(srv.URL, "mh_t", nil), Model: "gemma4:26b", Kind: "clue", Ref: "puzzle:1"}
	got, err := q.Generate(context.Background(), Request{System: "s", Prompt: "p", MaxTokens: 9, Schema: map[string]any{"type": "object"}})
	if err != nil || got != "hello" {
		t.Fatalf("%q %v", got, err)
	}
	body := sent["body"].(map[string]any)
	opts := body["options"].(map[string]any)
	if sent["priority"] != "bulk" || sent["endpoint"] != "chat" || sent["kind"] != "clue" || body["think"] != false ||
		body["model"] != "gemma4:26b" || body["format"] == nil || opts["num_predict"] != 9.0 || opts["num_ctx"] != 16384.0 {
		t.Errorf("sent %v", sent)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	down := &Queued{Hub: modelhub.New("http://127.0.0.1:1", "mh_t", nil), Model: "m"}
	if _, err := down.Generate(ctx, Request{}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("down: %v", err)
	}
}

func TestQueuedEmbed(t *testing.T) {
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(202)
		w.Write([]byte(`{"id":1,"state":"done","result":{"embeddings":[[1,2],[3,4]]}}`))
	}))
	defer srv.Close()
	q := &Queued{Hub: modelhub.New(srv.URL, "mh_t", nil), Model: "nomic-embed-text", Ref: "paper:u:d:rank"}
	got, err := q.Embed(context.Background(), "nomic-embed-text", []string{"a", "b"})
	if err != nil || len(got) != 2 || got[1][1] != 4 {
		t.Fatalf("%v %v", got, err)
	}
	body := sent["body"].(map[string]any)
	if sent["endpoint"] != "embed" || sent["kind"] != "embed" || sent["priority"] != "bulk" || sent["ref"] != "paper:u:d:rank" ||
		body["model"] != "nomic-embed-text" || len(body["input"].([]any)) != 2 {
		t.Errorf("sent %v", sent)
	}
	if _, err := q.Embed(context.Background(), "nomic-embed-text", []string{"a"}); err == nil {
		t.Error("2 vectors for 1 text: no error")
	}
}
