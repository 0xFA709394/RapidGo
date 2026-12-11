package auth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/internal/bcrypt"

	"github.com/rapidgo/rapidgo/auth"
)

func TestPasswordHashAndCompare(t *testing.T) {
	hash, err := auth.HashPasswordWithCost("correct horse battery staple", bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" || strings.Contains(hash, "correct horse") {
		t.Fatalf("unsafe password hash %q", hash)
	}
	if err := auth.ComparePassword(hash, "correct horse battery staple"); err != nil {
		t.Fatalf("ComparePassword() error = %v", err)
	}
	if err := auth.ComparePassword(hash, "wrong"); !errors.Is(err, auth.ErrPasswordMismatch) {
		t.Fatalf("wrong password error = %v", err)
	}
	if err := auth.ComparePassword("not-a-bcrypt-hash", "wrong"); err == nil || errors.Is(err, auth.ErrPasswordMismatch) {
		t.Fatalf("invalid hash error = %v", err)
	}
}

func TestPasswordNeedsRehash(t *testing.T) {
	hash, err := auth.HashPasswordWithCost("password", bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	needs, err := auth.PasswordNeedsRehash(hash, bcrypt.DefaultCost)
	if err != nil || !needs {
		t.Fatalf("PasswordNeedsRehash() = %v, %v", needs, err)
	}
	needs, err = auth.PasswordNeedsRehash(hash, bcrypt.MinCost)
	if err != nil || needs {
		t.Fatalf("same-cost PasswordNeedsRehash() = %v, %v", needs, err)
	}
	if _, err := auth.PasswordNeedsRehash("invalid", bcrypt.DefaultCost); err == nil {
		t.Fatal("expected invalid hash error")
	}
	if _, err := auth.PasswordNeedsRehash(hash, -1); err == nil {
		t.Fatal("expected invalid target cost error")
	}
}

func TestHashPasswordValidatesInput(t *testing.T) {
	if _, err := auth.HashPassword(""); !errors.Is(err, auth.ErrPasswordEmpty) {
		t.Fatalf("empty password error = %v", err)
	}
	if _, err := auth.HashPassword(strings.Repeat("x", 73)); !errors.Is(err, auth.ErrPasswordTooLong) {
		t.Fatalf("long password error = %v", err)
	}
	multibyte := strings.Repeat("密", 24)
	if _, err := auth.HashPasswordWithCost(multibyte, bcrypt.MinCost); err != nil {
		t.Fatalf("72-byte UTF-8 password should be accepted: %v", err)
	}
	if _, err := auth.HashPasswordWithCost("password", -1); err == nil {
		t.Fatal("expected invalid cost error")
	}
}
