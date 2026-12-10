// Package netguard checks URLs that people type into the app (a provider's
// base URL) before the server calls them: the application half of the SSRF
// defence. The NetworkPolicy is the network half.
//
// Rules: http(s) only, no credentials, query or fragment; https and a public
// address unless the host is listed in OUTBOUND_ALLOW_HOSTS, which only
// whoever deploys the app can set.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

var ErrBlocked = errors.New("blocked URL")

// Resolver is swappable in tests.
var Resolver = func(ctx context.Context, host string) ([]net.IP, error) {
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	return ips, err
}

// AllowedHosts reads OUTBOUND_ALLOW_HOSTS (comma-separated host names or IPs).
func AllowedHosts() map[string]bool {
	out := map[string]bool{}
	for _, h := range strings.Split(os.Getenv("OUTBOUND_ALLOW_HOSTS"), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			out[h] = true
		}
	}
	return out
}

var blockedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

// Public reports whether ip is a routable public address.
func Public(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

func blocked(why string) error { return fmt.Errorf("%w: %s", ErrBlocked, why) }

// Check validates raw and returns it normalised (no trailing slash).
func Check(ctx context.Context, raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", blocked("must be an http(s) URL with a host")
	}
	if u.User != nil {
		return "", blocked("credentials in the URL are not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", blocked("no query string or fragment")
	}
	host := strings.ToLower(u.Hostname())
	allowed := AllowedHosts()[host]
	if u.Scheme == "http" && !allowed {
		return "", blocked("http is only allowed for hosts in OUTBOUND_ALLOW_HOSTS")
	}
	if !allowed {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else if ips, err = Resolver(ctx, host); err != nil || len(ips) == 0 {
			return "", blocked("the host does not resolve")
		}
		for _, ip := range ips {
			if !Public(ip) {
				return "", blocked("private, loopback or link-local addresses need OUTBOUND_ALLOW_HOSTS")
			}
		}
	}
	return strings.TrimRight(u.String(), "/"), nil
}
