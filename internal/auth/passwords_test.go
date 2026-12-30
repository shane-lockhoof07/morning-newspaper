package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"ai-newspaper/internal/gate"
)

func TestHashAndVerify(t *testing.T) {
	ctx := context.Background()
	verify := func(hash, pw string) bool {
		ok, err := Verify(ctx, hash, pw)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	h, err := Hash(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !verify(h, "correct horse battery") || verify(h, "wrong") || verify("", "anything") {
		t.Fatal("verify")
	}
	h2, _ := Hash(ctx, "correct horse battery")
	if h == h2 {
		t.Fatal("salted hashes must differ")
	}
	if _, err := Hash(ctx, "short"); !errors.Is(err, ErrWeakPassword) {
		t.Fatal("policy")
	}
	for _, bad := range []string{"$argon2id$v=19$m=32768,t=3,p=2$c2FsdHNhbHQ$", "$argon2id$v=19$m=999999999,t=3,p=2$c2FsdHNhbHQ$AAAAAAAAAAAAAAAAAAAAAA", "plain", "$bcrypt$x"} {
		if verify(bad, "x") {
			t.Errorf("malformed hash verified: %q", bad)
		}
	}
}

// An unknown user's check costs what a real one does: the same settings, and
// the same lengths of salt and key.
func TestUnknownUsersCostTheSame(t *testing.T) {
	h, err := Hash(context.Background(), "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	real, dummy := strings.Split(h, "$"), strings.Split(dummyHash, "$")
	if len(dummy) != len(real) || dummy[1] != real[1] || dummy[2] != real[2] || dummy[3] != real[3] ||
		len(dummy[4]) != len(real[4]) || len(dummy[5]) != len(real[5]) {
		t.Fatalf("%s is not like %s", dummyHash, h)
	}
}

// busy replaces Hashing with a gate somebody is already in.
func busy(t *testing.T) {
	t.Helper()
	old := Hashing
	t.Cleanup(func() { Hashing = old })
	Hashing = gate.New(1, 10*time.Millisecond)
	if _, err := Hashing.Enter(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordsWaitTheirTurnAndSayWhenBusy(t *testing.T) {
	ctx := context.Background()
	h, err := Hash(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	busy(t)
	for _, hash := range []string{h, ""} { // a user's, and an unknown user's
		if ok, err := Verify(ctx, hash, "correct horse battery"); ok || !errors.Is(err, ErrBusy) {
			t.Errorf("verify: %v %v", ok, err)
		}
	}
	if _, err := Hash(ctx, "correct horse battery"); !errors.Is(err, ErrBusy) {
		t.Errorf("hash: %v", err)
	}
}

func TestWindowCountsAttemptsMadeTogether(t *testing.T) {
	w := &Window{Limit: 3, Span: time.Minute}
	var mu sync.Mutex
	var wg sync.WaitGroup
	taken := 0
	for range 20 {
		wg.Go(func() {
			if w.Take("a") {
				mu.Lock()
				taken++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if taken != 3 || w.Take("a") || !w.Take("b") {
		t.Fatalf("%d taken of a limit of 3", taken)
	}
	w.Undo("a")
	if !w.Take("a") || w.Take("a") {
		t.Fatal("undo gives back one")
	}
	w.Undo("b")
	w.Undo("b") // nothing left to take back
}

// One check at a time: more callers at once take no more memory.
func BenchmarkVerify(b *testing.B) {
	h, _ := Hash(context.Background(), "correct horse battery")
	for _, n := range []int{1, 8} {
		b.Run(fmt.Sprintf("at-once-%d", n), func(b *testing.B) {
			b.ReportAllocs()
			b.SetParallelism(n)
			b.RunParallel(func(p *testing.PB) {
				for p.Next() {
					Verify(context.Background(), h, "wrong wrong wrong")
				}
			})
		})
	}
}
