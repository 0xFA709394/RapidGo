package auth_test

import (
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
)

func TestTokenKeyringRotation(t *testing.T) {
	keys := map[string]string{"old": "old-secret", "current": "current-secret"}
	keyring, err := auth.NewTokenKeyring(keys)
	if err != nil {
		t.Fatal(err)
	}
	keys["old"] = "mutated-outside-keyring"
	for _, keyID := range []string{"old", "current"} {
		secret := keyID + "-secret"
		claims := auth.NewClaims("rapidgo", "user-"+keyID, nil, nil, time.Hour)
		token, err := auth.SignTokenWithKeyID(keyID, secret, claims)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := keyring.ParseToken(token, auth.TokenOptions{Issuer: "rapidgo"})
		if err != nil || parsed.UserID != "user-"+keyID {
			t.Fatalf("ParseToken(%s) = %#v, %v", keyID, parsed, err)
		}
	}
}

func TestTokenKeyringRejectsUnknownOrMissingKeyID(t *testing.T) {
	keyring, err := auth.NewTokenKeyring(map[string]string{"current": "secret"})
	if err != nil {
		t.Fatal(err)
	}
	claims := auth.NewClaims("rapidgo", "user", nil, nil, time.Hour)
	unknown, err := auth.SignTokenWithKeyID("unknown", "other-secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.ParseToken(unknown, auth.TokenOptions{}); err == nil {
		t.Fatal("unknown kid should be rejected")
	}
	withoutKeyID, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.ParseToken(withoutKeyID, auth.TokenOptions{}); err == nil {
		t.Fatal("missing kid should be rejected")
	}
}

func TestTokenKeyringValidatesConfiguration(t *testing.T) {
	for _, keys := range []map[string]string{
		nil,
		{"": "secret"},
		{"current": ""},
	} {
		if _, err := auth.NewTokenKeyring(keys); err == nil {
			t.Fatalf("NewTokenKeyring(%#v) should fail", keys)
		}
	}
	if _, err := auth.SignTokenWithKeyID("", "secret", nil); err == nil {
		t.Fatal("empty key ID should be rejected")
	}
	if _, err := auth.SignTokenWithKeyID("current", "", nil); err == nil {
		t.Fatal("empty secret should be rejected")
	}
}
