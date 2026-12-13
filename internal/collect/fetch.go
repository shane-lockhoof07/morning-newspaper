package collect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"ai-newspaper/internal/netguard"
)

// UserAgent identifies the app to the sites it reads.
const UserAgent = "MorningEdition/0.1 (self-hosted personal newspaper)"

// MaxBody caps any response the collectors read.
const MaxBody = 5 << 20

// ErrPrivateAddress means a user-entered address pointed into the private
// network and the host isn't in OUTBOUND_ALLOW_HOSTS.
var ErrPrivateAddress = errors.New("private network address not allowed")

// NewClient returns the client every collector uses. Addresses come from
// users, so the check runs at connect time, on the IP actually dialled: a
// name that resolves (or is re-pointed, or redirects) to a private address
// is refused unless OUTBOUND_ALLOW_HOSTS names the host.
func NewClient(timeout time.Duration) *http.Client {
	allowed := netguard.AllowedHosts()
	guarded := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || !netguard.Public(ip) {
			return ErrPrivateAddress
		}
		return nil
	}}
	open := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			if allowed[strings.ToLower(host)] {
				return open.DialContext(ctx, network, addr)
			}
			return guarded.DialContext(ctx, network, addr)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("redirect to a non-web address")
		}
		return nil
	}}
}

// get fetches raw with the app's headers and returns at most MaxBody bytes.
func get(ctx context.Context, c *http.Client, raw string, accept string) ([]byte, error) {
	return getAuth(ctx, c, raw, accept, "")
}

// getAuth is get with a bearer token, when there is one.
func getAuth(ctx context.Context, c *http.Client, raw, accept, token string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("not a web address: %q", raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{resp.StatusCode}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxBody {
		return nil, errors.New("response too large")
	}
	return b, nil
}

type statusError struct{ code int }

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d", e.code) }

// Explain turns a fetch error into something a non-technical person can act
// on. The raw error goes to the log.
func Explain(err error) string {
	var se *statusError
	var dnsErr *net.DNSError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrPrivateAddress):
		return "That address is on a private network. The server's administrator has to allow it first."
	case errors.As(err, &se) && se.code == http.StatusNotFound:
		return "Nothing found at that address (404). Check the address."
	case errors.As(err, &se) && (se.code == http.StatusUnauthorized || se.code == http.StatusForbidden):
		return fmt.Sprintf("The site refused access (%d).", se.code)
	case errors.As(err, &se):
		return fmt.Sprintf("The site answered with an error (%d). It may be down; it will be tried again.", se.code)
	case errors.As(err, &dnsErr):
		return "That site's name couldn't be found. Check the address."
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Timeout"):
		return "The site took too long to answer. It will be tried again."
	case errors.Is(err, ErrNoFeedFound):
		return "No news feed found on that site. If the site has an RSS link, paste that address instead."
	case errors.Is(err, errNotFeed):
		return "That address isn't a news feed. Look for an RSS or Atom link on the site."
	default:
		return "Couldn't read this source: " + err.Error()
	}
}
