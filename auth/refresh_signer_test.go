package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
)

func TestRefreshManagerAccessSigner(t *testing.T) {
	mr := miniredis.RunT(t)
	store, err := auth.NewRedisRefreshStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	keyring, err := auth.NewTokenKeyring(map[string]string{"current": "current-secret"})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := auth.NewRefreshManager(auth.RefreshOptions{
		Issuer: "rapidgo", Store: store,
		AccessTTL: time.Hour, RefreshTTL: time.Hour,
		Signer: func(claims *auth.Claims) (string, error) {
			return auth.SignTokenWithKeyID("current", "current-secret", claims)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	pair, err := manager.Issue(context.Background(), "user-42", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := keyring.ParseToken(pair.AccessToken, auth.TokenOptions{Issuer: "rapidgo"})
	if err != nil || claims.UserID != "user-42" {
		t.Fatalf("issued access token = %#v, %v", claims, err)
	}
	rotated, err := manager.Refresh(context.Background(), pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	claims, err = keyring.ParseToken(rotated.AccessToken, auth.TokenOptions{Issuer: "rapidgo"})
	if err != nil || claims.UserID != "user-42" || rotated.RefreshToken == pair.RefreshToken {
		t.Fatalf("rotated pair = %#v, claims = %#v, err = %v", rotated, claims, err)
	}
}

func TestRefreshManagerRequiresSecretOrSigner(t *testing.T) {
	if _, err := auth.NewRefreshManager(auth.RefreshOptions{Store: &failingRefreshStore{}}); err == nil {
		t.Fatal("expected missing secret/signer error")
	}
}

type failingRefreshStore struct{}

func (*failingRefreshStore) Save(context.Context, string, auth.Principal, time.Duration) error {
	return nil
}
func (*failingRefreshStore) Consume(context.Context, string) (auth.Principal, error) {
	return auth.Principal{}, auth.ErrInvalidRefreshToken
}
func (*failingRefreshStore) Revoke(context.Context, string) error { return nil }
