package auth_test

import (
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
)

func TestJWTRejectsEmptySecrets(t *testing.T) {
	claims := auth.NewClaims("rapidgo", "user-42", nil, nil, time.Hour)
	for _, secret := range []string{"", " ", "\t"} {
		if _, err := auth.SignToken(secret, claims); err == nil {
			t.Fatalf("SignToken(%q) should fail", secret)
		}
		if _, err := auth.SignTokenWithKeyID("current", secret, claims); err == nil {
			t.Fatalf("SignTokenWithKeyID(%q) should fail", secret)
		}
		if _, err := auth.NewTokenKeyring(map[string]string{"current": secret}); err == nil {
			t.Fatalf("NewTokenKeyring(%q) should fail", secret)
		}
	}
	token, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseToken("", token); errorsx.From(err).Code != errorsx.CodeUnauthorized {
		t.Fatalf("ParseToken empty secret error = %v", err)
	}
	if _, err := auth.ParseToken(" ", token); errorsx.From(err).Code != errorsx.CodeUnauthorized {
		t.Fatalf("ParseToken whitespace secret error = %v", err)
	}
}
