// Package updater asks app-updater (github.com/shane-lockhoof07/updater) about
// new releases of the paper, and to install one. The token works for the paper
// only, and only for its newest release.
package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	base, token string
	http        *http.Client
}

func New(base, token string) *Client {
	return &Client{strings.TrimRight(base, "/"), token, &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type Status struct {
	App          string   `json:"app"` // its name at the updater
	Current      string   `json:"current"`
	Latest       string   `json:"latest"`
	Available    bool     `json:"update_available"`
	CanUpdate    bool     `json:"can_update"`
	ManualSteps  bool     `json:"manual_steps"`
	SchemaChange bool     `json:"schema_change"`
	Why          []string `json:"why"` // why CanUpdate is false
	URL          string   `json:"release_url"`
	CheckError   string   `json:"check_error"`
	Hold         *struct {
		Reason string `json:"reason"`
	} `json:"hold"`
	Job *Job `json:"job"` // running, or the last one
}

type Job struct {
	ID       string     `json:"id"`
	From     string     `json:"from"`
	To       string     `json:"to"`
	Phase    string     `json:"phase"`
	Outcome  string     `json:"outcome"`
	Reasons  []string   `json:"reasons"`
	Finished *time.Time `json:"finished"`
}

func (j *Job) Running() bool { return j != nil && j.Phase != "done" }

// Refused is the updater saying no, with a reason for people.
type Refused struct{ Msg string }

func (r *Refused) Error() string { return r.Msg }

func (c *Client) Status(ctx context.Context) (*Status, error) {
	s := &Status{}
	return s, c.do(ctx, "GET", "/v1/app", nil, s)
}

// Update starts the update to version to: the one the person saw.
func (c *Client) Update(ctx context.Context, to string) error {
	return c.do(ctx, "POST", "/v1/app/update", map[string]string{"to": to}, nil)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var p struct {
			Error string `json:"error"`
		}
		json.Unmarshal(b, &p)
		if resp.StatusCode == http.StatusConflict && p.Error != "" {
			return &Refused{p.Error}
		}
		return fmt.Errorf("the updater answered %s: %s", resp.Status, p.Error)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.Join(errors.New("the updater's answer is unreadable"), err)
	}
	return nil
}
