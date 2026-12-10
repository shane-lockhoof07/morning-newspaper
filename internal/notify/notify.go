// Package notify tells a reader their paper is ready, through ntfy
// (https://ntfy.sh): a free phone app, no account needed. Tapping the
// notification opens the paper.
//
// Only the fact that the paper is ready is sent, never anything from it.
package notify

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/store"
)

// Sender posts to ntfy topics.
type Sender struct {
	Client *http.Client
	Now    func() time.Time
}

// Send posts the "delivered" message for n. When n.DeliverAt is later today
// in loc, ntfy holds the message until then.
func (s *Sender) Send(ctx context.Context, n *store.Notify, loc *time.Location, test bool) error {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	msg := "Your paper has been delivered!"
	if test {
		msg = "This is a test. Your paper will arrive like this."
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.URL, strings.NewReader(msg))
	if err != nil {
		return err
	}
	req.Header.Set("Title", "The Morning Edition")
	req.Header.Set("Tags", "newspaper")
	if n.PaperURL != "" {
		req.Header.Set("Click", n.PaperURL)
	}
	if !test && n.DeliverAt != "" && loc != nil {
		local := now.In(loc)
		at, err := time.ParseInLocation("2006-01-02 15:04", local.Format("2006-01-02")+" "+n.DeliverAt, loc)
		if err == nil && at.Sub(now) > 15*time.Second {
			req.Header.Set("At", fmt.Sprint(at.Unix()))
		}
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("ntfy answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// ForUser sends the reader's "delivered" notification, if they set one up.
func (s *Sender) ForUser(ctx context.Context, st *store.Store, userID string) error {
	n, err := st.Notify(ctx, userID)
	if err != nil || n == nil {
		return err
	}
	loc := time.UTC
	if p, err := st.Prefs(ctx, userID); err == nil {
		if l, err := time.LoadLocation(p.Timezone); err == nil {
			loc = l
		}
	}
	return s.Send(ctx, n, loc, false)
}
