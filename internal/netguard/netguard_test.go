package netguard

import (
	"context"
	"errors"
	"net"
	"testing"
)

func resolveTo(ip string) func(context.Context, string) ([]net.IP, error) {
	return func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP(ip)}, nil }
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	orig := Resolver
	defer func() { Resolver = orig }()

	Resolver = resolveTo("93.184.216.34")
	if got, err := Check(ctx, "https://api.example.com/v1/"); err != nil || got != "https://api.example.com/v1" {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{"ftp://x.example", "https://user:pw@x.example", "https://x.example/?a=1",
		"https://x.example/#f", "http://x.example", "not a url", "https://"} {
		if _, err := Check(ctx, bad); !errors.Is(err, ErrBlocked) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.43.0.1", "192.168.1.20", "100.101.102.103", "169.254.169.254", "::1", "fd00::1"} {
		Resolver = resolveTo(ip)
		if _, err := Check(ctx, "https://sneaky.example.com"); !errors.Is(err, ErrBlocked) {
			t.Errorf("a name resolving to %s must be refused", ip)
		}
	}
	if _, err := Check(ctx, "https://169.254.169.254/latest"); !errors.Is(err, ErrBlocked) {
		t.Error("literal metadata address")
	}

	t.Setenv("OUTBOUND_ALLOW_HOSTS", "ollama.lan, 192.168.1.20")
	Resolver = resolveTo("192.168.1.20")
	for _, ok := range []string{"http://ollama.lan:11434/v1", "http://192.168.1.20:11434/v1"} {
		if _, err := Check(ctx, ok); err != nil {
			t.Errorf("%q is allow-listed: %v", ok, err)
		}
	}
}
