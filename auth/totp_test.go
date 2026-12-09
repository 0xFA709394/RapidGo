package auth_test

import (
	"encoding/base32"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
)

func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	tests := []struct {
		unix int64
		code string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	}
	for _, tt := range tests {
		code, err := auth.GenerateTOTP(secret, time.Unix(tt.unix, 0), auth.TOTPOptions{Digits: 8})
		if err != nil || code != tt.code {
			t.Fatalf("GenerateTOTP(%d) = %q, %v; want %q", tt.unix, code, err, tt.code)
		}
	}
}

func TestTOTPVerifySkewAndInvalidCode(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	at := time.Unix(59, 0)
	if err := auth.VerifyTOTP(secret, "94287082", at, auth.TOTPOptions{Digits: 8, Skew: 0}); err != nil {
		t.Fatal(err)
	}
	nextCode, err := auth.GenerateTOTP(secret, at.Add(30*time.Second), auth.TOTPOptions{Digits: 8})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.VerifyTOTP(secret, nextCode, at, auth.TOTPOptions{Digits: 8, Skew: 0}); !errors.Is(err, auth.ErrInvalidTOTP) {
		t.Fatalf("out-of-window error = %v", err)
	}
	if err := auth.VerifyTOTP(secret, nextCode, at, auth.TOTPOptions{Digits: 8, Skew: 1}); err != nil {
		t.Fatalf("skew verification error = %v", err)
	}
	if err := auth.VerifyTOTP(secret, "invalid", at, auth.TOTPOptions{Digits: 8}); !errors.Is(err, auth.ErrInvalidTOTP) {
		t.Fatalf("invalid code error = %v", err)
	}
}

func TestNewTOTPSecretAndProvisioningURL(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 32 {
		t.Fatalf("secret length = %d", len(secret))
	}
	uri, err := auth.TOTPProvisioningURL(secret, auth.TOTPOptions{Issuer: "Rapid Go", AccountName: "alice@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if parsed.Scheme != "otpauth" || query.Get("secret") != secret || query.Get("issuer") != "Rapid Go" ||
		query.Get("digits") != "6" || query.Get("period") != "30" || query.Get("algorithm") != "SHA1" {
		t.Fatalf("provisioning URI = %q", uri)
	}
	if _, err := auth.TOTPProvisioningURL(secret, auth.TOTPOptions{}); err == nil {
		t.Fatal("expected issuer/account error")
	}
}
