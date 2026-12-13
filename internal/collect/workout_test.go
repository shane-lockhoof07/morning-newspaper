package collect

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"ai-newspaper/internal/crypto"
	"ai-newspaper/internal/store"
)

func TestWorkoutReadsTodaysPlan(t *testing.T) {
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "127.0.0.1")
	status, body := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/feed/today" || r.Header.Get("Authorization") != "Bearer wta_test" {
			t.Errorf("asked for %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	st, ctx := newStore(t), context.Background()
	st.Keys, _ = crypto.Parse("1:" + crypto.NewKey())
	u, _ := st.CreateUser(ctx, "alice", "", "correct horse battery", false)
	add := func(url, token string) store.Source {
		t.Helper()
		id, err := st.AddSource(ctx, u, store.SourceInput{Kind: "workout", Config: map[string]string{"url": url}, Secrets: map[string]string{"token": token}})
		if err != nil {
			t.Fatal(err)
		}
		src, err := st.SourceByID(ctx, u, id)
		if err != nil {
			t.Fatal(err)
		}
		return *src
	}
	src := add(srv.URL, "wta_test")
	c := &Workout{Store: st, Client: NewClient(0)}

	body = `{"date":"2026-12-12","sessions":[{"title":"Tempo run","start_time":"06:30","duration_min":50,"distance":"6.0 mi",
		"description":"- 10 min easy\n- 20 min tempo\n  - not a race\n*Builds threshold*"},
		{"title":"Lower body","exercises":["Goblet squat, 3 x 8, 50 lb"]}]}`
	items, err := c.Collect(ctx, src)
	if err != nil || len(items) != 1 {
		t.Fatalf("%v %v", items, err)
	}
	if items[0].ExternalID != "day:2026-12-12" || items[0].Title != "Tempo run, Lower body" {
		t.Errorf("%+v", items[0])
	}
	run := items[0].Data["sessions"].([]any)[0].(map[string]any)
	if want := []string{"10 min easy", "20 min tempo; not a race"}; !reflect.DeepEqual(run["steps"], want) {
		t.Errorf("steps %q", run["steps"])
	}

	body = `{"date":"2026-12-12","sessions":[]}`
	if items, err = c.Collect(ctx, src); err != nil || items[0].Title != "Nothing planned" {
		t.Errorf("rest day: %+v %v", items, err)
	}

	for _, tc := range []struct {
		status int
		body   string
		want   string
	}{
		{401, "{}", errWorkoutToken},
		{404, "{}", errWorkoutNotFound},
		{200, "<!DOCTYPE html>", errWorkoutNotFound},
		{200, "{}", errWorkoutNotFound},
	} {
		status, body = tc.status, tc.body
		_, err := c.Collect(ctx, src)
		var ue errUnavailable
		if !errors.As(err, &ue) || string(ue) != tc.want {
			t.Errorf("%d %q: %v", tc.status, tc.body, err)
		}
	}

	// The token never goes over plain http to a host nobody allowed.
	t.Setenv("OUTBOUND_ALLOW_HOSTS", "")
	if _, err := c.Collect(ctx, src); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Errorf("plain http: %v", err)
	}
}
