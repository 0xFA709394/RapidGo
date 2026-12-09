package auth_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/auth"
)

func TestRandomToken(t *testing.T) {
	first, err := auth.RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("random tokens are identical")
	}
	if len(first) != 43 || strings.ContainsAny(first, "+/=") {
		t.Fatalf("token is not raw URL-safe base64: %q", first)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(first)
	if err != nil || len(decoded) != auth.DefaultTokenBytes {
		t.Fatalf("decoded token length = %d, %v", len(decoded), err)
	}
	custom, err := auth.RandomTokenSize(16)
	if err != nil || len(custom) != 22 {
		t.Fatalf("16-byte token = %q, %v", custom, err)
	}
}

func TestRandomTokenValidatesSize(t *testing.T) {
	for _, size := range []int{-1, 0, 15, 65} {
		if _, err := auth.RandomTokenSize(size); err == nil {
			t.Fatalf("size %d should be rejected", size)
		}
	}
}

func TestVerifyTokenHash(t *testing.T) {
	token, err := auth.RandomToken()
	if err != nil {
		t.Fatal(err)
	}
	hash := auth.HashToken(token)
	if len(hash) != 64 || hash == token || strings.Contains(hash, token) {
		t.Fatalf("unexpected token hash %q", hash)
	}
	if !auth.VerifyTokenHash(hash, token) {
		t.Fatal("valid token was rejected")
	}
	if auth.VerifyTokenHash(hash, token+"x") {
		t.Fatal("tampered token was accepted")
	}
	if auth.VerifyTokenHash(hash, "") {
		t.Fatal("empty token was accepted")
	}
	if auth.VerifyTokenHash("invalid", token) || auth.VerifyTokenHash("abcd", token) {
		t.Fatal("invalid hash was accepted")
	}
}
