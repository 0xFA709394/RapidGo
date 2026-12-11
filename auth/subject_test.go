package auth_test

import (
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/jwt"

	"github.com/rapidgo/rapidgo/auth"
)

func TestParseTokenUsesStandardSubjectAsUserID(t *testing.T) {
	claims := jwt.RegisteredClaims{
		Subject:   "external-user",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}
	token, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := auth.ParseToken("secret", token)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.UserID != "external-user" || parsed.Principal().UserID != "external-user" {
		t.Fatalf("subject fallback = %#v", parsed)
	}
}

func TestParseTokenRejectsMissingSubject(t *testing.T) {
	claims := auth.NewClaims("rapidgo", "user", nil, nil, time.Hour)
	claims.UserID = " "
	claims.Subject = ""
	token, err := auth.SignToken("secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseToken("secret", token); err == nil {
		t.Fatal("token without a non-empty subject should be rejected")
	}
}
