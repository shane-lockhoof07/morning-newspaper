package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"ai-newspaper/internal/store"
)

// Interests and Preferences share one row in the database; each page must
// save only its own half.
func TestGuidanceAndPreferencesRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.st.CreateUser(context.Background(), "alice", "", pw, false)
	c := e.login("alice")
	guidance := url.Values{"profile": {"Denver news <b>please</b>"}, "learned_note": {"* Likes maps"}}
	e.post(c, "/paper/settings/interests/guidance", guidance)
	if code, _, _ := e.post(c, "/paper/settings/preferences", url.Values{"style": {"Three sentences."},
		"timezone": {"America/Denver"}, "cloud_mode": {"public"}}); code != http.StatusSeeOther {
		t.Fatalf("%d", code)
	}
	_, body, _ := e.get(c, "/paper/settings/interests")
	if !strings.Contains(body, "Denver news &lt;b&gt;please&lt;/b&gt;") || !strings.Contains(body, "* Likes maps") {
		t.Error("saving the preferences lost the guidance, or it isn't escaped")
	}
	e.post(c, "/paper/settings/interests/guidance", guidance)
	_, body, _ = e.get(c, "/paper/settings/preferences")
	for _, want := range []string{"Three sentences.", "America/Denver", `value="public" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("saving the guidance lost %q", want)
		}
	}
}

func TestEditInterest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	e.st.CreateUser(ctx, "bob", "", pw, false)
	c := e.login("alice")
	_, _, h := e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"search"}, "name": {"Archeology"}, "weight": {"2"}})
	if h.Get("Location") != "/paper/settings/interests?saved=interest" {
		t.Fatalf("added to %s", h.Get("Location"))
	}
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"search"}, "name": {"Cycling"}, "weight": {"1"}})
	if _, body, _ := e.get(c, "/paper/settings/sources"); strings.Contains(body, "Archeology") {
		t.Error("an interest is listed under Sources")
	}
	list, _ := e.st.Sources(ctx, a)
	id := list[0].ID
	if _, err := e.st.DB.Exec(`INSERT INTO feedback (user_id, source_id, headline, topic, kind, created_at)
		VALUES (?, ?, 'Old pots', 'Archeology', 'up', '2099-01-01T00:00:00Z')`, a, id); err != nil {
		t.Fatal(err)
	}
	path := "/paper/settings/interests/" + strconv.FormatInt(id, 10)

	form := url.Values{"name": {"Archaeology"}, "description": {"New digs"}, "query": {""}, "region": {"GB"}, "weight": {"3"},
		"reach": {store.ReachWeek}}
	if code, _, _ := e.post(e.login("bob"), path, form); code != http.StatusBadRequest {
		t.Errorf("bob edited alice's interest: %d", code)
	}
	if code, body, _ := e.post(c, path, form); code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", code, body)
	}
	src, _ := e.st.SourceByID(ctx, a, id)
	if src.Name != "Archaeology" || src.Config["query"] != "Archaeology" || src.Config["topic"] != "Archaeology" || src.Config["region"] != "GB" ||
		src.Config["reach"] != store.ReachWeek {
		t.Errorf("edited to %+v", src)
	}
	topics, _ := e.st.Topics(ctx, a)
	if len(topics) != 2 || topics[0].Name != "Archaeology" || topics[0].Weight != 3 {
		t.Errorf("topics %+v", topics)
	}
	if _, body, _ := e.get(c, "/paper/settings/interests"); !strings.Contains(body, `<option value="week" selected>`) ||
		!strings.Contains(body, "· from the last week") {
		t.Error("the interest's reach isn't shown")
	}
	var topic string
	e.st.DB.QueryRow(`SELECT topic FROM feedback`).Scan(&topic)
	if topic != "Archaeology" {
		t.Errorf("the old rating stayed under %q", topic)
	}

	// A name that's taken keeps what was typed, in that interest's form only.
	form.Set("name", "cycling")
	form.Set("description", "Half-typed words")
	if code, body, _ := e.post(c, path, form); code != http.StatusBadRequest || !strings.Contains(body, "already have an interest") ||
		strings.Count(body, "Half-typed words") != 1 {
		t.Errorf("duplicate name: %d", code)
	}
	if _, _, h := e.post(c, "/paper/settings/sources/"+strconv.FormatInt(id, 10)+"/delete", nil); h.Get("Location") != "/paper/settings/interests?saved=removed" {
		t.Errorf("removed to %s", h.Get("Location"))
	}
	if topics, _ = e.st.Topics(ctx, a); len(topics) != 1 {
		t.Errorf("its amount stayed behind: %+v", topics)
	}
}

func TestSectionsFromSites(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	c := e.login("alice")
	e.post(c, "/paper/settings/sources/add", url.Values{"kind": {"rss"}, "name": {"Wire"}, "url": {"https://good.example/feed"}, "topic": {"Tech"}})
	e.st.AddTopic(ctx, a, "Lonely", 1)
	_, body, _ := e.get(c, "/paper/settings/interests")
	if !strings.Contains(body, "Amount of Tech") || strings.Count(body, "Nothing brings in news") != 1 {
		t.Errorf("sections:\n%s", body)
	}
	e.post(c, "/paper/settings/topics/add", url.Values{"name": {"Tech"}, "weight": {"2"}})
	if topics, _ := e.st.Topics(ctx, a); len(topics) != 2 || topics[0].Name != "Tech" || topics[0].Weight != 2 {
		t.Errorf("%+v", topics)
	}
}
