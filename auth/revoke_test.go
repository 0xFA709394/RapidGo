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

func TestRedisTokenRevoker(t *testing.T) {
	mr := miniredis.RunT(t)
	revoker, err := auth.NewRedisTokenRevoker(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	revoked, err := revoker.Revoked(ctx, "jti-42")
	if err != nil || revoked {
		t.Fatalf("initial Revoked() = %v, %v", revoked, err)
	}
	if err := revoker.Revoke(ctx, "jti-42", time.Minute); err != nil {
		t.Fatal(err)
	}
	revoked, err = revoker.Revoked(ctx, "jti-42")
	if err != nil || !revoked {
		t.Fatalf("Revoked() = %v, %v", revoked, err)
	}
	mr.FastForward(2 * time.Minute)
	revoked, err = revoker.Revoked(ctx, "jti-42")
	if err != nil || revoked {
		t.Fatalf("expired Revoked() = %v, %v", revoked, err)
	}
	if err := revoker.Revoke(ctx, "", time.Minute); !errors.Is(err, auth.ErrInvalidTokenID) {
		t.Fatalf("empty ID error = %v", err)
	}
	if err := revoker.Revoke(ctx, "jti", 0); err == nil {
		t.Fatal("expected TTL error")
	}
}

func TestNewClaimsIncludesUniqueJTI(t *testing.T) {
	first := auth.NewClaims("test", "user", nil, nil, time.Hour)
	second := auth.NewClaims("test", "user", nil, nil, time.Hour)
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("claims IDs = %q, %q", first.ID, second.ID)
	}
}
