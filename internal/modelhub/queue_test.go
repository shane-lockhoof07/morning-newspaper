package modelhub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// queue serves each poll with the next reply; the last one repeats.
func queue(t *testing.T, deleted *atomic.Bool, polls ...func(http.ResponseWriter)) *Hub {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mh_t" {
			t.Errorf("no token on %s", r.URL)
		}
		switch r.Method {
		case "POST":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if r.URL.Path != "/api/requests" || in["model"] != "m" || in["priority"] != Bulk || in["body"] == nil {
				t.Errorf("request %s %v", r.URL, in)
			}
			w.WriteHeader(202)
			w.Write([]byte(`{"id":41,"state":"queued"}`))
		case "GET":
			i := int(n.Add(1)) - 1
			polls[min(i, len(polls)-1)](w)
		case "DELETE":
			deleted.Store(true)
			w.WriteHeader(204)
		}
	}))
	t.Cleanup(srv.Close)
	old := pollPause
	pollPause = time.Millisecond
	t.Cleanup(func() { pollPause = old })
	return New(srv.URL, "mh_t", nil)
}

func says(code int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { w.WriteHeader(code); w.Write([]byte(body)) }
}

var testReq = QueueRequest{Model: "m", Endpoint: "chat", Priority: Bulk, Kind: "clue", Ref: "r", Body: map[string]any{"x": 1}}

func TestRunWaitsForTheResult(t *testing.T) {
	// Still queued, then model-hub restarts, then done.
	h := queue(t, nil, says(200, `{"id":41,"state":"queued","position":2}`), says(502, ``),
		says(200, `{"id":41,"state":"done","status_code":200,"result":{"ok":true}}`))
	got, err := h.Run(context.Background(), testReq)
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("%s %v", got, err)
	}
}

func TestRunRetriesUntilItConnects(t *testing.T) {
	h := queue(t, nil, says(200, `{"id":41,"state":"done","result":{"ok":true}}`))
	tries := 0
	h.HTTP.Transport = &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if tries++; tries < 3 {
			addr = "127.0.0.1:1"
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	if _, err := h.Run(context.Background(), testReq); err != nil || tries < 3 {
		t.Errorf("%v after %d tries", err, tries)
	}
}

func TestRunFailures(t *testing.T) {
	h := queue(t, nil, says(200, `{"id":41,"state":"failed","error":"timed out after 10m0s"}`))
	var qe *QueueError
	if _, err := h.Run(context.Background(), testReq); !errors.As(err, &qe) || qe.Reason != "failed: timed out after 10m0s" {
		t.Errorf("failed: %v", err)
	}
	h = queue(t, nil, says(401, `{"error":"unauthorized"}`))
	if _, err := h.Run(context.Background(), testReq); !errors.As(err, &qe) || qe.Code != 401 {
		t.Errorf("401 should end the wait: %v", err)
	}
	oldDial := dialGiveUp
	dialGiveUp = 20 * time.Millisecond
	defer func() { dialGiveUp = oldDial }()
	if _, err := New("http://127.0.0.1:1", "mh_t", nil).Run(context.Background(), testReq); !errors.Is(err, ErrQueueUnreachable) {
		t.Errorf("down: %v", err)
	}
	var off *Hub
	if _, err := off.Run(context.Background(), testReq); err == nil {
		t.Error("no hub: want an error")
	}
}

func TestRunWithdrawsWhenGivenUp(t *testing.T) {
	var deleted atomic.Bool
	h := queue(t, &deleted, func(w http.ResponseWriter) {
		time.Sleep(20 * time.Millisecond)
		w.Write([]byte(`{"id":41,"state":"queued"}`))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, err := h.Run(ctx, testReq); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if !deleted.Load() {
		t.Error("the request wasn't withdrawn")
	}
}

func TestRunGivesUpOnARequestThatIsntStarted(t *testing.T) {
	var deleted atomic.Bool
	h := queue(t, &deleted, func(w http.ResponseWriter) {
		time.Sleep(10 * time.Millisecond)
		w.Write([]byte(`{"id":41,"state":"queued"}`))
	})
	r := testReq
	r.MaxWait = 30 * time.Millisecond
	if _, err := h.Run(context.Background(), r); !errors.Is(err, ErrNotRun) {
		t.Fatal(err)
	}
	if !deleted.Load() {
		t.Error("the request wasn't withdrawn")
	}
}

func TestRunLetsAStartedRequestFinish(t *testing.T) {
	// It starts just as the wait ends: model-hub refuses to withdraw it.
	started := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			started = true
			says(409, `{"error":"not_queued"}`)(w)
		case started:
			time.Sleep(20 * time.Millisecond)
			says(200, `{"id":41,"state":"done","result":{"ok":true}}`)(w)
		default:
			time.Sleep(10 * time.Millisecond)
			says(200, `{"id":41,"state":"queued"}`)(w)
		}
	}))
	defer srv.Close()
	r := testReq
	r.MaxWait = 30 * time.Millisecond
	got, err := New(srv.URL, "mh_t", nil).Run(context.Background(), r)
	if err != nil || string(got) != `{"ok":true}` || !started {
		t.Fatalf("%s %v, started %v", got, err, started)
	}
}
