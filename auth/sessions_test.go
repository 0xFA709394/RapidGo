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

func TestSessionRegistryListRemoveAndRevokeAll(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	revoker, _ := auth.NewRedisTokenRevoker(client, "")
	registry, err := auth.NewSessionRegistry(client, revoker, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := registry.Register(ctx, "user-42", "jti-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(ctx, "user-42", "jti-2", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	sessions, err := registry.Sessions(ctx, "user-42")
	if err != nil || len(sessions) != 2 || sessions[0].JTI != "jti-1" || sessions[1].JTI != "jti-2" {
		t.Fatalf("Sessions() = %#v, %v", sessions, err)
	}
	if err := registry.Remove(ctx, "user-42", "jti-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	revoked, _ := revoker.Revoked(ctx, "jti-1")
	if !revoked {
		t.Fatal("removed session was not revoked")
	}
	sessions, _ = registry.Sessions(ctx, "user-42")
	if len(sessions) != 1 || sessions[0].JTI != "jti-2" {
		t.Fatalf("sessions after Remove = %#v", sessions)
	}
	if err := registry.RevokeAll(ctx, "user-42"); err != nil {
		t.Fatal(err)
	}
	revoked, _ = revoker.Revoked(ctx, "jti-2")
	if !revoked {
		t.Fatal("RevokeAll missed active session")
	}
	sessions, _ = registry.Sessions(ctx, "user-42")
	if len(sessions) != 0 {
		t.Fatalf("sessions after RevokeAll = %#v", sessions)
	}
	if err := registry.Register(ctx, "user-42", "jti-3", time.Hour); err != nil {
		t.Fatal(err)
	}
	revoked, _ = revoker.Revoked(ctx, "jti-3")
	if revoked {
		t.Fatal("new login after RevokeAll should be allowed")
	}
}

func TestSessionRegistryRevokeAllIncludesRefreshTokens(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	revoker, _ := auth.NewRedisTokenRevoker(client, "")
	refreshStore, _ := auth.NewRedisRefreshStore(client, "")
	manager, _ := auth.NewRefreshManager(auth.RefreshOptions{Secret: "secret", Store: refreshStore})
	registry, _ := auth.NewSessionRegistry(client, revoker, "")
	registry = registry.WithRefreshStore(refreshStore)
	ctx := context.Background()
	if err := registry.Register(ctx, "user-42", "jti-access", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterRefresh(ctx, "user-42", "refresh-token", auth.Principal{UserID: "user-42"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := registry.RevokeAll(ctx, "user-42"); err != nil {
		t.Fatal(err)
	}
	revoked, _ := revoker.Revoked(ctx, "jti-access")
	if !revoked {
		t.Fatal("access token was not revoked")
	}
	if _, err := manager.Refresh(ctx, "refresh-token"); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("refresh token should be revoked by RevokeAll: %v", err)
	}
}

func TestSessionRegistryExpiresOldSessions(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	revoker, _ := auth.NewRedisTokenRevoker(client, "")
	registry, _ := auth.NewSessionRegistry(client, revoker, "")
	if err := registry.Register(context.Background(), "user-42", "old-jti", time.Second); err != nil {
		t.Fatal(err)
	}
	for _, key := range mr.Keys() {
		if err := client.ZAdd(context.Background(), key, redisx.Z{Score: 1, Member: "old-jti"}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	sessions, err := registry.Sessions(context.Background(), "user-42")
	if err != nil || len(sessions) != 0 {
		t.Fatalf("expired sessions = %#v, %v", sessions, err)
	}
}

func TestSessionRegistryGoRedisDriver(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr(), Driver: redisx.DriverGoRedis})
	t.Cleanup(func() { _ = client.Close() })
	revoker, err := auth.NewRedisTokenRevoker(client, "")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := auth.NewSessionRegistry(client, revoker, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := registry.Register(ctx, "user-1", "jti-1", time.Hour); err != nil {
		t.Fatal(err)
	}
	sessions, err := registry.Sessions(ctx, "user-1")
	if err != nil || len(sessions) != 1 || sessions[0].JTI != "jti-1" {
		t.Fatalf("sessions = %+v %v", sessions, err)
	}
	if err := registry.RevokeAll(ctx, "user-1"); err != nil {
		t.Fatal(err)
	}
	if revoked, _ := revoker.Revoked(ctx, "jti-1"); !revoked {
		t.Fatal("go-redis revoke all did not revoke")
	}
}
