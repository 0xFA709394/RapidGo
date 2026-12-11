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

func newRefreshManager(t *testing.T) (*auth.RefreshManager, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	store, err := auth.NewRedisRefreshStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewRefreshManager(auth.RefreshOptions{
		Secret: "secret", Issuer: "test", AccessTTL: time.Hour, RefreshTTL: time.Hour, Store: store,
	})
	if err != nil {
		t.Fatal(err)
	}
	return manager, mr
}

func TestRefreshTokenRotationAndRevoke(t *testing.T) {
	manager, _ := newRefreshManager(t)
	ctx := context.Background()
	pair, err := manager.Issue(ctx, "user-42", []string{"admin"}, []string{"order:read"})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := auth.ParseToken("secret", pair.AccessToken)
	if err != nil || claims.UserID != "user-42" || claims.ID == "" || claims.Roles[0] != "admin" || claims.Permissions[0] != "order:read" {
		t.Fatalf("access claims = %#v, %v", claims, err)
	}
	rotated, err := manager.Refresh(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.RefreshToken == pair.RefreshToken || rotated.AccessToken == pair.AccessToken {
		t.Fatal("token pair was not rotated")
	}
	if _, err := manager.Refresh(ctx, pair.RefreshToken); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("old refresh reuse error = %v", err)
	}
	if err := manager.Revoke(ctx, rotated.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Refresh(ctx, rotated.RefreshToken); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("revoked refresh error = %v", err)
	}
	if _, err := manager.Refresh(ctx, "invalid"); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("unknown refresh error = %v", err)
	}
}

func TestRefreshTokenConcurrentRotationOnlySucceedsOnce(t *testing.T) {
	manager, _ := newRefreshManager(t)
	pair, err := manager.Issue(context.Background(), "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const count = 10
	var successes atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.Refresh(context.Background(), pair.RefreshToken)
			if err == nil {
				successes.Add(1)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, auth.ErrInvalidRefreshToken) {
			t.Fatalf("unexpected refresh error = %v", err)
		}
	}
	if successes.Load() != 1 {
		t.Fatalf("concurrent refresh successes = %d, want 1", successes.Load())
	}
}

func TestRefreshTokenExpiry(t *testing.T) {
	manager, mr := newRefreshManager(t)
	pair, err := manager.Issue(context.Background(), "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mr.FastForward(2 * time.Hour)
	if _, err := manager.Refresh(context.Background(), pair.RefreshToken); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("expired refresh error = %v", err)
	}
}

func TestRefreshTokenReuseIsDetected(t *testing.T) {
	manager, _ := newRefreshManager(t)
	ctx := context.Background()
	pair, err := manager.Issue(ctx, "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Refresh(ctx, pair.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Refresh(ctx, pair.RefreshToken); !errors.Is(err, auth.ErrRefreshTokenReuse) ||
		!errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("reuse error = %v", err)
	}
}
