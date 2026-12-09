package storage_test

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/storage"
)

func TestSignedURL(t *testing.T) {
	signer, err := storage.NewURLSigner("secret")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := signer.SignedURL("https://cdn.example.com/private", "reports/user 1.pdf", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(signed, "/reports/user%201.pdf?") {
		t.Fatalf("signed URL = %q", signed)
	}
	parsed, err := url.Parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	expires, _ := strconv.ParseInt(parsed.Query().Get("expires"), 10, 64)
	if err := signer.Verify("reports/user 1.pdf", expires, parsed.Query().Get("signature")); err != nil {
		t.Fatal(err)
	}
	if err := signer.Verify("reports/other.pdf", expires, parsed.Query().Get("signature")); !errors.Is(err, storage.ErrInvalidURLSignature) {
		t.Fatalf("wrong key error = %v", err)
	}
	if err := signer.Verify("reports/user 1.pdf", expires, strings.Repeat("0", 64)); !errors.Is(err, storage.ErrInvalidURLSignature) {
		t.Fatalf("tampered signature error = %v", err)
	}
}

func TestSignedURLExpirationAndValidation(t *testing.T) {
	signer, _ := storage.NewURLSigner("secret")
	expires := time.Now().Add(-time.Hour).Unix()
	signature, err := signer.Signature("private.txt", expires)
	if err != nil {
		t.Fatal(err)
	}
	if err := signer.Verify("private.txt", expires, signature); !errors.Is(err, storage.ErrURLExpired) {
		t.Fatalf("expired URL error = %v", err)
	}
	if _, err := signer.SignedURL("https://example.com", "key", 0); err == nil {
		t.Fatal("expected TTL error")
	}
	if _, err := signer.SignedURL("https://example.com?x=1", "key", time.Hour); err == nil {
		t.Fatal("expected base URL error")
	}
	if _, err := storage.NewURLSigner(""); err == nil {
		t.Fatal("expected secret error")
	}
}
