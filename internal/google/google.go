// Package google talks to Google for the paper: the OAuth sign-in (with
// PKCE), token refresh and revocation, and read-only Calendar and Gmail.
//
// It uses only read-only scopes; the paper can never send, delete or change
// anything in the reader's account.
package google

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Scopes the paper may ask for.
const (
	ScopeCalendar = "https://www.googleapis.com/auth/calendar.readonly"
	ScopeGmail    = "https://www.googleapis.com/auth/gmail.readonly"
)

// Endpoints are Google's addresses; tests point them at a fake.
type Endpoints struct {
	Auth     string
	Token    string
	Revoke   string
	Calendar string // Calendar API base
	Gmail    string // Gmail API base
}

// Live are Google's real endpoints.
var Live = Endpoints{
	Auth:     "https://accounts.google.com/o/oauth2/v2/auth",
	Token:    "https://oauth2.googleapis.com/token",
	Revoke:   "https://oauth2.googleapis.com/revoke",
	Calendar: "https://www.googleapis.com/calendar/v3",
	Gmail:    "https://gmail.googleapis.com/gmail/v1",
}

// App is the server's own Google sign-in ("OAuth client"), created by the
// administrator in their Google Cloud project.
type App struct {
	ClientID     string
	ClientSecret string
	Endpoints    Endpoints
	Client       *http.Client
}

func (a *App) ep() Endpoints {
	if a.Endpoints.Auth == "" {
		return Live
	}
	return a.Endpoints
}

// ErrRevoked means the reader's access is gone: they removed it in their
// Google account, or it expired (a Google project left in "Testing" ends
// access after 7 days). They need to connect again.
var ErrRevoked = errors.New("google access was revoked or has expired")

// NewVerifier returns a PKCE code verifier and a random state value.
func NewVerifier() (verifier, state string) {
	b := make([]byte, 48)
	rand.Read(b)
	s := make([]byte, 24)
	rand.Read(s)
	return base64.RawURLEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(s)
}

// AuthURL is where the reader is sent to grant access.
func (a *App) AuthURL(redirectURI, state, verifier string, scopes []string) string {
	sum := sha256.Sum256([]byte(verifier))
	v := url.Values{}
	v.Set("client_id", a.ClientID)
	v.Set("redirect_uri", redirectURI)
	v.Set("response_type", "code")
	v.Set("scope", strings.Join(scopes, " "))
	v.Set("access_type", "offline") // a refresh token, to read overnight
	v.Set("prompt", "consent")      // always return one, even on reconnecting
	v.Set("include_granted_scopes", "false")
	v.Set("state", state)
	v.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	v.Set("code_challenge_method", "S256")
	return a.ep().Auth + "?" + v.Encode()
}

// Token is what Google hands back.
type Token struct {
	Access  string
	Refresh string
	Expiry  time.Time
	Scopes  []string // as granted: the reader may untick one
}

// Has reports whether a scope was granted.
func (t Token) Has(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

func (a *App) token(ctx context.Context, form url.Values) (Token, error) {
	form.Set("client_id", a.ClientID)
	form.Set("client_secret", a.ClientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.ep().Token, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.Client.Do(req)
	if err != nil {
		return Token{}, err
	}
	defer resp.Body.Close()
	var tr tokenReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tr); err != nil {
		return Token{}, fmt.Errorf("google token: HTTP %d", resp.StatusCode)
	}
	switch {
	case tr.Error == "invalid_grant":
		return Token{}, ErrRevoked
	case tr.Error == "invalid_client" || tr.Error == "unauthorized_client":
		return Token{}, errors.New("Google rejected this server's sign-in (client ID or secret is wrong)")
	case tr.Error != "":
		return Token{}, fmt.Errorf("google: %s %s", tr.Error, tr.Description)
	case resp.StatusCode != http.StatusOK || tr.AccessToken == "":
		return Token{}, fmt.Errorf("google token: HTTP %d", resp.StatusCode)
	}
	return Token{Access: tr.AccessToken, Refresh: tr.RefreshToken,
		Expiry: time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second), Scopes: strings.Fields(tr.Scope)}, nil
}

// Exchange turns the code from the sign-in redirect into tokens.
func (a *App) Exchange(ctx context.Context, code, redirectURI, verifier string) (Token, error) {
	return a.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {redirectURI}, "code_verifier": {verifier}})
}

// Refresh gets a fresh access token.
func (a *App) Refresh(ctx context.Context, refresh string) (Token, error) {
	return a.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

// Revoke ends the paper's access (on disconnect). Errors are only logged:
// the token is deleted here either way.
func (a *App) Revoke(ctx context.Context, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.ep().Revoke,
		strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadRequest {
		return fmt.Errorf("revoke: HTTP %d", resp.StatusCode)
	}
	return nil
}

// apiError is a Google API failure.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("google API: HTTP %d %s", e.Status, e.Message) }

// NotEnabled reports a Google API that the project hasn't switched on.
func NotEnabled(err error) (api string, ok bool) {
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusForbidden && strings.Contains(ae.Message, "has not been used") {
		if strings.Contains(ae.Message, "calendar") {
			return "Google Calendar API", true
		}
		return "Gmail API", true
	}
	return "", false
}

func (a *App) getJSON(ctx context.Context, access, address string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	resp, err := a.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(body, &e)
		if resp.StatusCode == http.StatusUnauthorized {
			return ErrRevoked
		}
		return &apiError{resp.StatusCode, e.Error.Message}
	}
	return json.Unmarshal(body, out)
}
