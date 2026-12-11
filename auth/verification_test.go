package auth_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
)

func newVerificationManager(t *testing.T) (*auth.VerificationManager, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	store, err := auth.NewRedisVerificationStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewVerificationManager(store, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return manager, mr
}

func TestVerificationCodeLifecycle(t *testing.T) {
	manager, _ := newVerificationManager(t)
	ctx := context.Background()
	code, err := manager.Issue(ctx, auth.VerificationRegistration, "user-42")
	if err != nil || len(code) != 6 {
		t.Fatalf("Issue() = %q, %v", code, err)
	}
	userID, err := manager.Verify(ctx, auth.VerificationRegistration, code)
	if err != nil || userID != "user-42" {
		t.Fatalf("Verify() = %q, %v", userID, err)
	}
	if _, err := manager.Verify(ctx, auth.VerificationRegistration, code); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("reused code error = %v", err)
	}
	code, _ = manager.Issue(ctx, auth.VerificationPasswordReset, "user-42")
	if _, err := manager.Verify(ctx, auth.VerificationRegistration, code); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("wrong purpose error = %v", err)
	}
	if err := manager.Revoke(ctx, auth.VerificationPasswordReset, code); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Verify(ctx, auth.VerificationPasswordReset, code); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("revoked code error = %v", err)
	}
	if _, err := manager.Verify(ctx, auth.VerificationRegistration, "000000"); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("unknown code error = %v", err)
	}
}

func TestVerificationCodeConcurrentConsumeOnlySucceedsOnce(t *testing.T) {
	manager, _ := newVerificationManager(t)
	code, _ := manager.Issue(context.Background(), auth.VerificationRegistration, "user-42")
	const count = 10
	var successes atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.Verify(context.Background(), auth.VerificationRegistration, code)
			if err == nil {
				successes.Add(1)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, auth.ErrInvalidVerificationCode) {
			t.Fatalf("unexpected error = %v", err)
		}
	}
	if successes.Load() != 1 {
		t.Fatalf("concurrent successes = %d, want 1", successes.Load())
	}
}

func TestVerificationCodeResendInvalidatesPreviousCode(t *testing.T) {
	manager, _ := newVerificationManager(t)
	ctx := context.Background()
	first, _ := manager.Issue(ctx, auth.VerificationRegistration, "user-42")
	second, _ := manager.Issue(ctx, auth.VerificationRegistration, "user-42")
	if _, err := manager.Verify(ctx, auth.VerificationRegistration, first); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("previous code should be invalid after resend: %v", err)
	}
	if userID, err := manager.Verify(ctx, auth.VerificationRegistration, second); err != nil || userID != "user-42" {
		t.Fatalf("new code should be valid: %q, %v", userID, err)
	}
	third, _ := manager.Issue(ctx, auth.VerificationRegistration, "user-42")
	if err := manager.RevokeAll(ctx, auth.VerificationRegistration, "user-42"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Verify(ctx, auth.VerificationRegistration, third); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("RevokeAll should reject code: %v", err)
	}
}

func TestVerificationCodeExpiry(t *testing.T) {
	manager, mr := newVerificationManager(t)
	code, _ := manager.Issue(context.Background(), auth.VerificationRegistration, "user-42")
	mr.FastForward(2 * time.Hour)
	if _, err := manager.Verify(context.Background(), auth.VerificationRegistration, code); !errors.Is(err, auth.ErrInvalidVerificationCode) {
		t.Fatalf("expired code error = %v", err)
	}
}
