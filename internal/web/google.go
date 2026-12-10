package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"ai-newspaper/internal/google"
)

const googleCookie = "paper_google"

// googleRedirect is the address Google sends the reader back to. It must be
// registered, exactly, in the Google Cloud project.
func (s *Server) googleRedirect(r *http.Request) string {
	return s.paperURL(r) + "google/callback"
}

// redirectProblem explains why Google will refuse this address, if it will:
// Google only accepts https addresses on a public domain name.
func (s *Server) redirectProblem(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	if host == "localhost" || host == "127.0.0.1" {
		return ""
	}
	switch {
	case net.ParseIP(host) != nil:
		return "You're using this page through an IP address. Google only accepts a name ending in a public domain."
	case !strings.Contains(host, "."):
		return "You're using this page through a short network name (" + host + "). Google only accepts a full name on a public domain."
	case strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localdomain"):
		return "You're using this page through a private network name. Google only accepts a name on a public domain."
	case !strings.HasPrefix(s.paperURL(r), "https://"):
		return "This page isn't using https. Google only accepts https addresses."
	}
	return ""
}

// googleApp is the server's Google sign-in, or nil if it isn't set up.
func (s *Server) googleApp(ctx context.Context) (*google.App, error) {
	cfg, err := s.Store.GoogleApp(ctx)
	if err != nil || !cfg.Configured() {
		return nil, err
	}
	secret, err := s.Store.GoogleSecret(ctx)
	if err != nil {
		return nil, err
	}
	client := s.GoogleClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &google.App{ClientID: cfg.ClientID, ClientSecret: secret, Endpoints: s.GoogleEndpoints, Client: client}, nil
}

func (s *Server) saveGoogleApp(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	err := s.Store.SaveGoogleApp(r.Context(), f.Get("client_id"), f.Get("client_secret"), f.Get("clear") == "1")
	s.afterPost(w, r, "google", "saved", err)
}

// googleConnect sends the reader to Google to grant read-only access.
func (s *Server) googleConnect(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	app, err := s.googleApp(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if app == nil {
		s.renderSettings(w, r, "google", http.StatusBadRequest, "Google isn't set up on this server yet.", nil)
		return
	}
	var scopes []string
	if r.PostForm.Get("calendar") == "on" {
		scopes = append(scopes, google.ScopeCalendar)
	}
	if r.PostForm.Get("gmail") == "on" {
		scopes = append(scopes, google.ScopeGmail)
	}
	if len(scopes) == 0 {
		s.renderSettings(w, r, "google", http.StatusBadRequest, "Choose Calendar, Gmail or both.", nil)
		return
	}
	verifier, state := google.NewVerifier()
	http.SetCookie(w, &http.Cookie{Name: googleCookie, Value: state + "." + verifier, Path: s.Base + "/google/",
		MaxAge: 600, HttpOnly: true, Secure: s.Sessions.Secure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, app.AuthURL(s.googleRedirect(r), state, verifier, scopes), http.StatusSeeOther)
}

// googleCallback is where Google sends the reader back.
func (s *Server) googleCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	q := r.URL.Query()
	c, err := r.Cookie(googleCookie)
	http.SetCookie(w, &http.Cookie{Name: googleCookie, Value: "", Path: s.Base + "/google/", MaxAge: -1,
		HttpOnly: true, Secure: s.Sessions.Secure, SameSite: http.SameSiteLaxMode})
	state, verifier, _ := strings.Cut(func() string {
		if err != nil {
			return ""
		}
		return c.Value
	}(), ".")
	switch {
	case q.Get("error") == "access_denied":
		s.renderSettings(w, r, "google", http.StatusOK, "Google wasn't connected: access was not granted.", nil)
		return
	case q.Get("error") != "":
		s.renderSettings(w, r, "google", http.StatusBadRequest, "Google answered with an error: "+q.Get("error"), nil)
		return
	case state == "" || verifier == "" || q.Get("state") != state || q.Get("code") == "":
		s.renderSettings(w, r, "google", http.StatusBadRequest,
			"That sign-in link has expired or didn't start here. Press Connect Google again.", nil)
		return
	}
	app, err := s.googleApp(ctx)
	if err != nil || app == nil {
		s.renderSettings(w, r, "google", http.StatusBadRequest, "Google isn't set up on this server.", nil)
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	tok, err := app.Exchange(tctx, q.Get("code"), s.googleRedirect(r), verifier)
	if err != nil {
		s.Log.Warn("google exchange", "err", err)
		s.renderSettings(w, r, "google", http.StatusBadGateway, "Google didn't complete the connection: "+err.Error(), nil)
		return
	}
	cal, mail := tok.Has(google.ScopeCalendar), tok.Has(google.ScopeGmail)
	if !cal && !mail {
		app.Revoke(tctx, tok.Access)
		s.renderSettings(w, r, "google", http.StatusOK,
			"Google was connected without access to Calendar or Gmail (the boxes were unticked), so nothing was saved.", nil)
		return
	}
	if tok.Refresh == "" {
		s.renderSettings(w, r, "google", http.StatusBadGateway,
			"Google didn't give overnight access. Remove this app at myaccount.google.com/permissions and connect again.", nil)
		return
	}
	email, err := app.Email(tctx, tok)
	if err != nil {
		s.Log.Warn("google email", "err", err)
		if api, ok := google.NotEnabled(err); ok {
			s.renderSettings(w, r, "google", http.StatusBadGateway, "The "+api+
				" isn't switched on in this server's Google Cloud project (step 2 of the setup). Switch it on, then connect again.", nil)
			return
		}
	}
	if err := s.Store.SaveGoogleAccount(ctx, u.ID, email, tok.Scopes, tok.Refresh); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.Store.EnsureGoogleSources(ctx, u.ID, cal, mail); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, s.Base+"/settings/google?saved=google", http.StatusSeeOther)
}

// googleDisconnect ends the paper's access and forgets the calendar and mail.
func (s *Server) googleDisconnect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if refresh, err := s.Store.GoogleRefreshToken(ctx, u.ID); err == nil && refresh != "" {
		if app, err := s.googleApp(ctx); err == nil && app != nil {
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := app.Revoke(rctx, refresh); err != nil {
				s.Log.Info("google revoke", "err", err)
			}
			cancel()
		}
	}
	err := s.Store.DeleteGoogleAccount(ctx, u.ID)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, s.Base+"/settings/google?saved=disconnected", http.StatusSeeOther)
}
