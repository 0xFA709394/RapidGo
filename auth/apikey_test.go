package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
)

func TestGenerateAPIKey(t *testing.T) {
	key, hash, err := auth.GenerateAPIKey("svc")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(key, "svc_") || len(hash) != 64 || hash == key || !auth.VerifyTokenHash(hash, key) {
		t.Fatalf("key = %q, hash = %q", key, hash)
	}
	defaultKey, _, err := auth.GenerateAPIKey("")
	if err != nil || !strings.HasPrefix(defaultKey, "ak_") {
		t.Fatalf("default key = %q, %v", defaultKey, err)
	}
	if _, _, err := auth.GenerateAPIKey("bad prefix"); err == nil {
		t.Fatal("expected invalid prefix error")
	}
}

func TestStaticAPIKeys(t *testing.T) {
	original := auth.Principal{UserID: "billing", Roles: []string{"service"}, Permissions: []string{"order:read"}}
	authenticator, err := auth.NewStaticAPIKeys(map[string]auth.Principal{"secret-key": original})
	if err != nil {
		t.Fatal(err)
	}
	original.Permissions[0] = "mutated"
	principal, err := authenticator(context.Background(), "secret-key")
	if err != nil || principal.UserID != "billing" || principal.Permissions[0] != "order:read" {
		t.Fatalf("Authenticate() = %#v, %v", principal, err)
	}
	principal.Permissions[0] = "changed-again"
	again, _ := authenticator(context.Background(), "secret-key")
	if again.Permissions[0] != "order:read" {
		t.Fatal("authenticator returned shared principal slices")
	}
	if _, err := authenticator(context.Background(), "wrong"); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("wrong key error = %v", err)
	}
	if _, err := authenticator(context.Background(), ""); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("empty key error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := authenticator(ctx, "secret-key"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v", err)
	}
	if _, err := auth.NewStaticAPIKeys(nil); err == nil {
		t.Fatal("expected empty key set error")
	}
}

func TestStaticAPIKeysWithExpiration(t *testing.T) {
	now := time.Now()
	authenticator, err := auth.NewStaticAPIKeysWithExpiration(map[string]auth.StaticAPIKey{
		"active-key": {
			Principal: auth.Principal{UserID: "billing", Permissions: []string{"order:read"}},
			ExpiresAt: now.Add(time.Hour),
		},
		"expired-key": {
			Principal: auth.Principal{UserID: "old-service"},
			ExpiresAt: now.Add(-time.Hour),
		},
		"permanent-key": {
			Principal: auth.Principal{UserID: "internal-service"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	principal, err := authenticator(context.Background(), "active-key")
	if err != nil || principal.UserID != "billing" {
		t.Fatalf("active key = %#v, %v", principal, err)
	}
	if _, err := authenticator(context.Background(), "expired-key"); !errors.Is(err, auth.ErrInvalidAPIKey) {
		t.Fatalf("expired key error = %v", err)
	}
	principal, err = authenticator(context.Background(), "permanent-key")
	if err != nil || principal.UserID != "internal-service" {
		t.Fatalf("permanent key = %#v, %v", principal, err)
	}
	if _, err := auth.NewStaticAPIKeysWithExpiration(nil); err == nil {
		t.Fatal("expected empty key set error")
	}
	if _, err := auth.NewStaticAPIKeysWithExpiration(map[string]auth.StaticAPIKey{
		"": {Principal: auth.Principal{UserID: "invalid"}},
	}); err == nil {
		t.Fatal("expected empty key error")
	}
}
