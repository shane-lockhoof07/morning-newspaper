package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"ai-newspaper/internal/store"
)

func TestSend(t *testing.T) {
	var got *http.Request
	var body string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
	}))
	defer ts.Close()
	den, _ := time.LoadLocation("America/Denver")
	now := time.Date(2026, 12, 9, 5, 10, 0, 0, den)
	s := &Sender{Client: ts.Client(), Now: func() time.Time { return now }}
	n := &store.Notify{URL: ts.URL + "/my-topic-abcdef", DeliverAt: "06:30", PaperURL: "https://pi/paper/"}
	if err := s.Send(context.Background(), n, den, false); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 9, 6, 30, 0, 0, den).Unix()
	if body != "Your paper has been delivered!" || got.Header.Get("Click") != "https://pi/paper/" ||
		got.Header.Get("At") != itoa(want) || got.URL.Path != "/my-topic-abcdef" {
		t.Fatalf("%q %v", body, got.Header)
	}
	// Made after the delivery time: sent at once.
	now = time.Date(2026, 12, 9, 7, 0, 0, 0, den)
	s.Send(context.Background(), n, den, false)
	if got.Header.Get("At") != "" {
		t.Fatal("delayed a late paper")
	}
	// A test is never delayed.
	now = time.Date(2026, 12, 9, 5, 10, 0, 0, den)
	s.Send(context.Background(), n, den, true)
	if got.Header.Get("At") != "" || body == "Your paper has been delivered!" {
		t.Fatal("test delayed or worded as real")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
