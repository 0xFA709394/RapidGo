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

func TestRefreshManagerAutomaticallyRegistersSessions(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	revoker, _ := auth.NewRedisTokenRevoker(client, "")
	refreshStore, _ := auth.NewRedisRefreshStore(client, "")
	registry, _ := auth.NewSessionRegistry(client, revoker, "")
	registry = registry.WithRefreshStore(refreshStore)
	manager, err := auth.NewRefreshManager(auth.RefreshOptions{
		Secret: "secret", Issuer: "test", AccessTTL: time.Hour, RefreshTTL: time.Hour,
		Store: refreshStore, Sessions: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := manager.Issue(context.Background(), "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims, _ := auth.ParseToken("secret", pair.AccessToken)
	sessions, err := registry.Sessions(context.Background(), "user-42")
	if err != nil || len(sessions) != 1 || sessions[0].JTI != claims.ID {
		t.Fatalf("registered sessions = %#v, %v", sessions, err)
	}
	if err := registry.RevokeAll(context.Background(), "user-42"); err != nil {
		t.Fatal(err)
	}
	revoked, _ := revoker.Revoked(context.Background(), claims.ID)
	if !revoked {
		t.Fatal("automatically registered access token was not revoked")
	}
	if _, err := manager.Refresh(context.Background(), pair.RefreshToken); !errors.Is(err, auth.ErrInvalidRefreshToken) {
		t.Fatalf("automatically registered refresh token was not revoked: %v", err)
	}
}
