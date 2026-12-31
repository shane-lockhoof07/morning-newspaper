// Package auth handles passwords, sessions, login rate limits and the client
// address.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"

	"ai-newspaper/internal/gate"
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

// Hashing lets one password be hashed or checked at a time, whoever it is for:
// each takes argonMemory, and side by side a few would need more than a small
// server has. On one processor they'd be no faster together. Tests replace it.
var Hashing = gate.New(1, 5*time.Second)

// ErrBusy means too many others were waiting to have a password checked.
var ErrBusy = gate.ErrBusy

func derive(ctx context.Context, pw string, salt []byte, t, m uint32, p uint8, n uint32) ([]byte, error) {
	leave, err := Hashing.Enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return argon2.IDKey([]byte(pw), salt, t, m, p, n), nil
}

var ErrWeakPassword = errors.New("password must be 10 to 256 characters")

// CheckPolicy validates a new password.
func CheckPolicy(pw string) error {
	if n := len([]rune(pw)); n < MinPassword || len(pw) > MaxPassword {
		return ErrWeakPassword
	}
	return nil
}

// Hash returns a PHC-format argon2id hash. The error is ErrWeakPassword or
// ErrBusy.
func Hash(ctx context.Context, pw string) (string, error) {
	if err := CheckPolicy(pw); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := derive(ctx, pw, salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	if err != nil {
		return "", err
	}
	return phc(salt, key), nil
}

func phc(salt, key []byte) string {
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime,
		argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key))
}

// dummyHash is verified against when the user doesn't exist (or has no
// password), so a wrong username costs the same time as a wrong password.
// It is of no password: making a real one took 32 MB at every start.
var dummyHash = phc(make([]byte, 16), make([]byte, argonKeyLen))

// Verify reports whether pw matches the hash. An empty hash never matches,
// but still costs a full verification. The error is ErrBusy.
func Verify(ctx context.Context, hash, pw string) (bool, error) {
	if len(pw) > MaxPassword {
		return false, nil
	}
	ok, err := verify(ctx, orDummy(hash), pw)
	return ok && hash != "", err
}

func orDummy(h string) string {
	if h == "" {
		return dummyHash
	}
	return h
}

func verify(ctx context.Context, hash, pw string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, nil
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, nil
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, nil
	}
	want, err := b64.DecodeString(parts[5])
	// A malformed hash never verifies (and must not reach argon2 with odd
	// parameters, which can panic or burn memory).
	if err != nil || len(want) < 16 || len(salt) < 8 || m == 0 || m > 1<<20 || t == 0 || t > 10 || p == 0 {
		return false, nil
	}
	got, err := derive(ctx, pw, salt, t, m, p, uint32(len(want)))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1, err
}
