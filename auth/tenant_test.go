package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
)

func TestTenantClaimsAndPrincipal(t *testing.T) {
	claims := auth.NewTenantClaims("test", "tenant-42", "user-42", []string{"admin"}, []string{"order:read"}, time.Hour)
	token, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := auth.ParseToken("secret", token)
	if err != nil || parsed.TenantID != "tenant-42" {
		t.Fatalf("tenant claims = %#v, %v", parsed, err)
	}
	ctx := auth.WithPrincipal(context.Background(), parsed.Principal())
	if got := auth.TenantIDFrom(ctx); got != "tenant-42" {
		t.Fatalf("TenantIDFrom() = %q", got)
	}
}

func TestRefreshPreservesTenant(t *testing.T) {
	manager, _ := newRefreshManager(t)
	pair, err := manager.IssueTenant(context.Background(), "tenant-42", "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := auth.ParseToken("secret", pair.AccessToken)
	if err != nil || claims.TenantID != "tenant-42" {
		t.Fatalf("tenant access claims = %#v, %v", claims, err)
	}
	rotated, err := manager.Refresh(context.Background(), pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	claims, err = auth.ParseToken("secret", rotated.AccessToken)
	if err != nil || claims.TenantID != "tenant-42" {
		t.Fatalf("rotated tenant claims = %#v, %v", claims, err)
	}
}
