// Package auth handles passwords, sessions, login rate limits and the client
// address.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	MinPassword = 10
	MaxPassword = 256
)

// argon2id parameters (OWASP's recommended minimum is m=19 MiB, t=2, p=1;
// these are a little stronger and still ~50 ms on a Pi 5).
const (
	argonTime    = 3
	argonMemory  = 32 * 1024
	argonThreads = 2
	argonKeyLen  = 32
)

var ErrWeakPassword = errors.New("password must be 10 to 256 characters")

// CheckPolicy validates a new password.
func CheckPolicy(pw string) error {
	if n := len([]rune(pw)); n < MinPassword || len(pw) > MaxPassword {
		return ErrWeakPassword
	}
	return nil
}

// Hash returns a PHC-format argon2id hash.
func Hash(pw string) (string, error) {
	if err := CheckPolicy(pw); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime,
		argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// dummyHash is verified against when the user doesn't exist (or has no
// password), so a wrong username costs the same time as a wrong password.
var dummyHash, _ = Hash("timing-equaliser-not-a-real-password")

// Verify reports whether pw matches the hash. An empty hash never matches,
// but still costs a full verification.
func Verify(hash, pw string) bool {
	if len(pw) > MaxPassword {
		return false
	}
	ok := verify(orDummy(hash), pw)
	return ok && hash != ""
}

func orDummy(h string) string {
	if h == "" {
		return dummyHash
	}
	return h
}

func verify(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := b64.DecodeString(parts[5])
	// A malformed hash never verifies (and must not reach argon2 with odd
	// parameters, which can panic or burn memory).
	if err != nil || len(want) < 16 || len(salt) < 8 || m == 0 || m > 1<<20 || t == 0 || t > 10 || p == 0 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
