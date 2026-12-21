package web

import (
	"errors"
	"net/http"
	"strings"

	"ai-newspaper/internal/auth"
	"ai-newspaper/internal/store"
)

// Sign-ups are by invitation only: an admin makes a link under Settings ›
// Users, and the person who opens it chooses their own username and
// password. Nobody else can make an account, so the server can face the
// internet.

const badInvite = "This invitation can't be used. It may have been used already, withdrawn, or expired " +
	"(they last a week). Ask whoever sent it for a new one."

func (s *Server) joinPage(w http.ResponseWriter, r *http.Request) {
	in, err := s.Store.InviteByToken(r.Context(), r.PathValue("token"))
	if errors.Is(err, store.ErrNotFound) {
		s.render(w, r, "join", http.StatusNotFound, view{Title: "Invitation", Error: badInvite})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "join", http.StatusOK, view{Title: "Join", Data: joinData{
		Token: r.PathValue("token"), Form: map[string]string{"display_name": in.Name}}})
}

type joinData struct {
	Token string
	Form  map[string]string
}

func (s *Server) joinSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ip := auth.ClientIP(r, s.Hops)
	if s.loginByIP.RetryAfter(ip) > 0 {
		s.render(w, r, "join", http.StatusTooManyRequests, view{Title: "Join",
			Error: "Too many attempts. Wait a few minutes and try again."})
		return
	}
	f := r.PostForm
	token := r.PathValue("token")
	d := joinData{Token: token, Form: map[string]string{
		"username": strings.TrimSpace(f.Get("username")), "display_name": f.Get("display_name")}}
	if f.Get("password") != f.Get("password2") {
		s.render(w, r, "join", http.StatusBadRequest, view{Title: "Join", Error: "The passwords don't match.", Data: d})
		return
	}
	id, err := s.Store.AcceptInvite(r.Context(), token, f.Get("username"), f.Get("display_name"), f.Get("password"))
	if errors.Is(err, store.ErrNotFound) {
		// Guessing at links counts against the same limit as guessing passwords.
		s.loginByIP.Hit(ip)
		s.render(w, r, "join", http.StatusNotFound, view{Title: "Invitation", Error: badInvite})
		return
	}
	if msg, ok := userError(err); ok {
		s.render(w, r, "join", http.StatusBadRequest, view{Title: "Join", Error: msg, Data: d})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Log.Info("invitation accepted", "user", id)
	s.startSession(w, r, id, "/settings/interests?saved=welcome")
}

// invite makes an invitation and shows its link this once.
func (s *Server) invite(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	token, err := s.Store.CreateInvite(r.Context(), userFrom(r.Context()).ID, r.PostForm.Get("name"))
	if err != nil {
		s.afterPost(w, r, "users", "", err)
		return
	}
	s.renderSettings(w, r, "users", http.StatusOK, "", map[string]string{"invite_url": s.inviteURL(r, token)})
}

func (s *Server) deleteInvite(w http.ResponseWriter, r *http.Request) {
	s.afterPost(w, r, "users", "uninvited", s.Store.DeleteInvite(r.Context(), r.PathValue("id")))
}

// inviteURL is the invitation's full address, as the admin reached this
// server: make it from the address the person invited will use.
func (s *Server) inviteURL(r *http.Request, token string) string {
	return s.paperURL(r) + "join/" + token
}
