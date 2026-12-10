package crypto

import (
	"strings"
	"testing"
)

func TestSealOpenAndContextBinding(t *testing.T) {
	k, err := Parse("1:" + NewKey())
	if err != nil {
		t.Fatal(err)
	}
	c, err := k.Seal("ai_provider:1:api_key", "sk-secret")
	if err != nil || !strings.HasPrefix(c, "v1.") || strings.Contains(c, "sk-secret") {
		t.Fatalf("%q %v", c, err)
	}
	if p, err := k.Open("ai_provider:1:api_key", c); err != nil || p != "sk-secret" {
		t.Fatalf("%q %v", p, err)
	}
	// Copied into another row, it must not decrypt.
	if _, err := k.Open("ai_provider:2:api_key", c); err == nil {
		t.Fatal("ciphertext moved to another row still decrypts")
	}
	// Tampered.
	if _, err := k.Open("ai_provider:1:api_key", c[:len(c)-4]+"AAAA"); err == nil {
		t.Fatal("tampered ciphertext decrypts")
	}
}

func TestRotation(t *testing.T) {
	old := NewKey()
	k1, _ := Parse("1:" + old)
	c1, _ := k1.Seal("x", "secret")
	k2, _ := Parse("1:" + old + ",2:" + NewKey())
	if k2.Current() != 2 {
		t.Fatal("highest version seals")
	}
	if p, err := k2.Open("x", c1); err != nil || p != "secret" {
		t.Fatal("old values still open with the old key present")
	}
	c2, _ := k2.Seal("x", "secret")
	if Version(c2) != 2 {
		t.Fatal(c2)
	}
	k3, _ := Parse("2:" + NewKey())
	if _, err := k3.Open("x", c1); err == nil {
		t.Fatal("a retired key's values can't be opened")
	}
}

func TestParseAndNoKey(t *testing.T) {
	for _, bad := range []string{"abc", "0:" + NewKey(), "1:short", "1:" + NewKey() + ",1:" + NewKey()} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) should fail", bad)
		}
	}
	empty, err := Parse("")
	if err != nil || empty.Configured() {
		t.Fatal("empty keyring")
	}
	if _, err := empty.Seal("x", "y"); err != ErrNoKey {
		t.Fatal("sealing without a key")
	}
	if Last4("sk-ant-1234567890abcd") != "abcd" || Last4("short") != "" {
		t.Fatal("last4")
	}
}
