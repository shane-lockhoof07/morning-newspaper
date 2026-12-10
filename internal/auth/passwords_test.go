package auth

import "testing"

func TestHashAndVerify(t *testing.T) {
	h, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !Verify(h, "correct horse battery") || Verify(h, "wrong") || Verify("", "anything") {
		t.Fatal("verify")
	}
	h2, _ := Hash("correct horse battery")
	if h == h2 {
		t.Fatal("salted hashes must differ")
	}
	if _, err := Hash("short"); err == nil {
		t.Fatal("policy")
	}
	for _, bad := range []string{"$argon2id$v=19$m=32768,t=3,p=2$c2FsdHNhbHQ$", "$argon2id$v=19$m=999999999,t=3,p=2$c2FsdHNhbHQ$AAAAAAAAAAAAAAAAAAAAAA", "plain", "$bcrypt$x"} {
		if Verify(bad, "x") {
			t.Errorf("malformed hash verified: %q", bad)
		}
	}
}
