package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ai-newspaper/internal/modelhub"
	"ai-newspaper/internal/store"
)

var inviteLink = regexp.MustCompile(`/paper/join/[A-Za-z0-9_-]+`)

func TestInviteMakesOneAccountOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.st.CreateUser(ctx, "alice", "", pw, false)
	e.st.CreateUser(ctx, "bob", "", pw, false)
	admin, member := e.login("alice"), e.login("bob")

	if code, _, _ := e.post(member, "/paper/settings/users/invite", url.Values{"name": {"Eve"}}); code != http.StatusForbidden {
		t.Fatalf("member made an invitation: %d", code)
	}
	code, body, _ := e.post(admin, "/paper/settings/users/invite", url.Values{"name": {"Mom"}})
	link := inviteLink.FindString(body)
	if code != 200 || link == "" {
		t.Fatalf("invite: %d\n%s", code, body)
	}
	// The link is shown once; afterwards only that it's waiting.
	if _, body, _ := e.get(admin, "/paper/settings/users"); strings.Contains(body, link) || !strings.Contains(body, "Mom") {
		t.Fatal("the link is shown again, or the invitation isn't listed")
	}

	mom := e.client()
	if code, body, _ := e.get(mom, link); code != 200 || !strings.Contains(body, `value="Mom"`) {
		t.Fatalf("join page: %d\n%s", code, body)
	}
	form := url.Values{"username": {"mom"}, "display_name": {"Mom"}, "password": {pw}, "password2": {"different!!"}}
	if code, body, _ := e.post(mom, link, form); code != http.StatusBadRequest || !strings.Contains(body, `value="mom"`) {
		t.Fatalf("mismatched passwords: %d", code)
	}
	form.Set("password2", pw)
	form.Set("username", "bob")
	if code, body, _ := e.post(mom, link, form); code != http.StatusBadRequest || !strings.Contains(body, "taken") {
		t.Fatalf("taken username: %d\n%s", code, body)
	}
	form.Set("username", "mom")
	code, _, h := e.post(mom, link, form)
	if code != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/paper/settings/interests") {
		t.Fatalf("join: %d %s", code, h.Get("Location"))
	}
	if code, _, _ := e.get(mom, "/paper/settings/interests"); code != 200 {
		t.Fatalf("signed in after joining: %d", code)
	}
	if code, _, _ := e.get(mom, "/paper/settings/users"); code != http.StatusNotFound {
		t.Fatal("an invited person is an admin")
	}
	e.login("mom")

	// Used up: a second account can't be made with it.
	form.Set("username", "mom2")
	if code, _, _ := e.post(e.client(), link, form); code != http.StatusNotFound {
		t.Fatalf("second use: %d", code)
	}
	if code, _, _ := e.get(e.client(), link); code != http.StatusNotFound {
		t.Fatalf("used link still opens: %d", code)
	}
	if code, _, _ := e.get(e.client(), "/paper/join/made-up"); code != http.StatusNotFound {
		t.Fatalf("made-up link: %d", code)
	}
	// The privacy page is open to anyone, for Google's consent screen.
	if code, body, _ := e.get(e.client(), "/paper/privacy"); code != 200 || !strings.Contains(body, "Limited Use") {
		t.Fatalf("privacy page: %d", code)
	} else if strings.Contains(body, "The model queue") || !strings.Contains(body, "nowhere else.") {
		t.Error("the privacy page mentions a queue that isn't set up")
	}
	// With model-hub, prompts are stored there for a while.
	e.srv.Editions.Hub = modelhub.New("http://127.0.0.1:1", "mh_t", nil)
	if _, body, _ := e.get(e.client(), "/paper/privacy"); !strings.Contains(body, "<h2>The model queue</h2>") {
		t.Error("the privacy page doesn't mention the model queue")
	}
}

func TestInviteCanBeWithdrawnAndExpires(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, _ := e.st.CreateUser(ctx, "alice", "", pw, false)
	admin := e.login("alice")

	_, body, _ := e.post(admin, "/paper/settings/users/invite", nil)
	link := inviteLink.FindString(body)
	list, _ := e.st.PendingInvites(ctx)
	if len(list) != 1 {
		t.Fatalf("pending: %v", list)
	}
	if code, _, _ := e.post(admin, "/paper/settings/users/invites/"+list[0].ID+"/delete", nil); code != http.StatusSeeOther {
		t.Fatalf("withdraw: %d", code)
	}
	if code, _, _ := e.get(e.client(), link); code != http.StatusNotFound {
		t.Fatalf("withdrawn link opens: %d", code)
	}

	token, _ := e.st.CreateInvite(ctx, a, "")
	e.st.Now = func() time.Time { return time.Now().Add(store.InviteLife + time.Minute) }
	if _, err := e.st.AcceptInvite(ctx, token, "late", "", pw); err != store.ErrNotFound {
		t.Fatalf("expired invitation: %v", err)
	}
	if list, _ := e.st.PendingInvites(ctx); len(list) != 0 {
		t.Fatalf("expired invitation listed: %v", list)
	}
}
