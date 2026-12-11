package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
)

func TestLoginGuardLocksAndExpires(t *testing.T) {
	mr := miniredis.RunT(t)
	guard, err := auth.NewLoginGuard(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), auth.LoginGuardOptions{
		MaxAttempts: 3, Window: time.Minute, Lockout: 15 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := guard.Fail(ctx, "user-42"); err != nil {
			t.Fatal(err)
		}
	}
	if err := guard.Fail(ctx, "user-42"); !errors.Is(err, auth.ErrLoginLocked) {
		t.Fatalf("third failure error = %v", err)
	}
	var lockErr *auth.LoginLockError
	if err := guard.Check(ctx, "user-42"); !errors.As(err, &lockErr) || lockErr.RetryAfter <= 0 {
		t.Fatalf("Check() error = %#v", err)
	}
	if err := guard.Check(ctx, "other-user"); err != nil {
		t.Fatalf("other user error = %v", err)
	}
	if err := guard.Fail(ctx, "user-42"); !errors.Is(err, auth.ErrLoginLocked) {
		t.Fatalf("failure while locked error = %v", err)
	}
	mr.FastForward(16 * time.Minute)
	if err := guard.Check(ctx, "user-42"); err != nil {
		t.Fatalf("lock should expire: %v", err)
	}
}

func TestLoginGuardSuccessClearsFailures(t *testing.T) {
	mr := miniredis.RunT(t)
	guard, _ := auth.NewLoginGuard(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), auth.LoginGuardOptions{MaxAttempts: 3})
	ctx := context.Background()
	_ = guard.Fail(ctx, "user-42")
	_ = guard.Fail(ctx, "user-42")
	if err := guard.Succeed(ctx, "user-42"); err != nil {
		t.Fatal(err)
	}
	if err := guard.Check(ctx, "user-42"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := guard.Fail(ctx, "user-42"); err != nil {
			t.Fatalf("failure %d after reset = %v", i, err)
		}
	}
	if err := guard.Fail(ctx, "user-42"); !errors.Is(err, auth.ErrLoginLocked) {
		t.Fatalf("threshold after reset error = %v", err)
	}
	if err := guard.Check(ctx, ""); err == nil {
		t.Fatal("expected empty user ID error")
	}
}
