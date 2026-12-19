// Package ai talks to the language models that write the paper: the
// reader's own model (Ollama, on a computer on their network) and an
// optional cloud model (Anthropic).
//
// Both are asked for JSON. Ollama is given the JSON schema and constrains
// its output to it; the cloud model is given the schema in the prompt, and
// the reply is checked the same way either way.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Request is one generation.
type Request struct {
	System    string
	Prompt    string
	Schema    map[string]any // the JSON shape the answer must have
	MaxTokens int
}

// Model writes text. Provider is "local" or "cloud".
type Model interface {
	Generate(ctx context.Context, req Request) (string, error)
	Provider() string
	Name() string
}

// ErrUnavailable means the model's server couldn't be reached at all (as
// opposed to answering badly): the computer is off or asleep, or the
// address is wrong.
var ErrUnavailable = errors.New("model server not reachable")

// StatusError is a model server's answer with an HTTP error status.
type StatusError struct {
	Who  string // "ollama", "embed", "cloud model"
	Code int
	Msg  string
}

func (e *StatusError) Error() string {
	if e.Msg == "" {
		return fmt.Sprintf("%s: HTTP %d", e.Who, e.Code)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Who, e.Code, e.Msg)
}

// KeepAlive is how long Ollama keeps a model loaded after a request: the
// household default for the fast models (model-hub's rules). A big model is
// released when the overnight run is done (Release).
const KeepAlive = "30m"

// httpClient is for admin-configured endpoints. The local model is on the
// private network by design, so the collectors' private-address guard does
// not apply; only an admin can set these addresses.
func httpClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		ResponseHeaderTimeout: 20 * time.Minute, // a large model on a small GPU is slow; that's fine overnight
		IdleConnTimeout:       time.Minute,
	}}
}

// ------------------------------------------------------------------ Ollama --

// Ollama is a model served by Ollama's own API (not its OpenAI-compatible
// one, which can't turn off "thinking" or constrain output to a schema).
type Ollama struct {
	BaseURL string // e.g. http://192.168.1.50:11434
	Model   string
	Client  *http.Client
}

func NewOllama(baseURL, model string) *Ollama {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	b = strings.TrimSuffix(b, "/v1") // accept the OpenAI-style address too
	return &Ollama{BaseURL: b, Model: model, Client: httpClient()}
}

func (o *Ollama) Provider() string { return "local" }
func (o *Ollama) Name() string     { return o.Model }

// Ping checks that the server answers and has the model.
func (o *Ollama) Ping(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, o.BaseURL+"/api/tags", nil)
	resp, err := o.Client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tags); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var names []string
	for _, m := range tags.Models {
		if m.Name == o.Model || m.Name == o.Model+":latest" {
			return nil
		}
		names = append(names, m.Name)
	}
	return fmt.Errorf("the model %q isn't installed on that computer (it has: %s)", o.Model, strings.Join(names, ", "))
}

// Models lists the installed models, for the settings page.
func (o *Ollama) Models(ctx context.Context) ([]string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, o.BaseURL+"/api/tags", nil)
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tags)
	var out []string
	for _, m := range tags.Models {
		out = append(out, m.Name)
	}
	return out, nil
}

// WaitUntilUp pings until the server answers with the model or the context
// ends: the computer may still be waking up.
func (o *Ollama) WaitUntilUp(ctx context.Context, every time.Duration) error {
	for {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := o.Ping(pctx)
		cancel()
		if err == nil || !errors.Is(err, ErrUnavailable) {
			return err // up, or up but misconfigured: waiting won't help
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(every):
		}
	}
}

// ollamaChat is the request for Ollama's /api/chat.
func ollamaChat(model string, r Request) map[string]any {
	body := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": r.System},
			{"role": "user", "content": r.Prompt},
		},
		"stream":     false,
		"think":      false,
		"keep_alive": KeepAlive,
		"options":    map[string]any{"temperature": 0.4, "num_ctx": 16384},
	}
	if r.Schema != nil {
		body["format"] = r.Schema
	}
	return body
}

func (o *Ollama) Generate(ctx context.Context, r Request) (string, error) {
	body := ollamaChat(o.Model, r)
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/chat", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", &StatusError{"ollama", resp.StatusCode, clip(string(raw), 300)}
	}
	return ollamaReply(raw)
}

// ollamaReply is the text in /api/chat's reply.
func ollamaReply(raw []byte) (string, error) {
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("ollama: bad reply: %v", err)
	}
	if out.Error != "" {
		return "", fmt.Errorf("ollama: %s", out.Error)
	}
	return out.Message.Content, nil
}

// --------------------------------------------------------------- Anthropic --

// Anthropic is a Claude model through the Messages API.
type Anthropic struct {
	Key     string
	Model   string
	BaseURL string // tests only
	Client  *http.Client
}

func NewAnthropic(key, model string) *Anthropic {
	if model == "" {
		model = "claude-opus-5-5"
	}
	return &Anthropic{Key: key, Model: model, BaseURL: "https://api.anthropic.com", Client: httpClient()}
}

func (a *Anthropic) Provider() string { return "cloud" }
func (a *Anthropic) Name() string     { return a.Model }

func (a *Anthropic) Generate(ctx context.Context, r Request) (string, error) {
	prompt := r.Prompt
	if r.Schema != nil {
		s, _ := json.Marshal(r.Schema)
		prompt += "\n\nAnswer with a single JSON object and nothing else. It must match this JSON schema:\n" + string(s)
	}
	maxTokens := r.MaxTokens
	if maxTokens == 0 {
		maxTokens = 4096
	}
	body := map[string]any{
		"model":      a.Model,
		"max_tokens": maxTokens,
		"system":     r.System,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.BaseURL+"/v1/messages", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.Key)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := a.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(raw, &e)
		return "", &StatusError{"cloud model", resp.StatusCode, clip(e.Error.Message, 300)}
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("cloud model: bad reply: %v", err)
	}
	var sb strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return sb.String(), nil
}

// ------------------------------------------------------------------ helpers --

// DecodeJSON reads the first JSON object in a model's reply into v,
// tolerating code fences or a sentence around it.
func DecodeJSON(reply string, v any) error {
	s := strings.TrimSpace(reply)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end < start {
		return fmt.Errorf("the model didn't answer in JSON: %q", clip(s, 200))
	}
	if err := json.Unmarshal([]byte(s[start:end+1]), v); err != nil {
		return fmt.Errorf("the model's JSON didn't parse: %v", err)
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Embed turns texts into vectors with an embedding model (for example
// nomic-embed-text), for ranking stories by how close they are to what the
// reader liked.
func (o *Ollama) Embed(ctx context.Context, model string, texts []string) ([][]float32, error) {
	body, _ := json.Marshal(map[string]any{"model": model, "input": texts, "truncate": true, "keep_alive": KeepAlive})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/embed", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
		Error      string      `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return nil, &StatusError{"embed", resp.StatusCode, ""}
	}
	if out.Error != "" || resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embed: %s (HTTP %d)", out.Error, resp.StatusCode)
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embed: %d vectors for %d texts", len(out.Embeddings), len(texts))
	}
	return out.Embeddings, nil
}

// Release unloads the model from the GPU now if it's a big one (more than
// bigModel bytes loaded), so it doesn't hold the GPU into the morning. Fast
// models stay loaded for KeepAlive.
func (o *Ollama) Release(ctx context.Context, bigModel int64) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.BaseURL+"/api/ps", nil)
	if err != nil {
		return false, err
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var ps struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
			Size  int64  `json:"size"`
		} `json:"models"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ps)
	resp.Body.Close()
	if err != nil {
		return false, fmt.Errorf("ollama: bad reply: %v", err)
	}
	for _, m := range ps.Models {
		if (m.Name != o.Model && m.Model != o.Model) || m.Size <= bigModel {
			continue
		}
		b, _ := json.Marshal(map[string]any{"model": o.Model, "keep_alive": 0})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/api/generate", bytes.NewReader(b))
		if err != nil {
			return false, err
		}
		resp, err := o.Client.Do(req)
		if err != nil {
			return false, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false, &StatusError{"ollama", resp.StatusCode, ""}
		}
		return true, nil
	}
	return false, nil
}
