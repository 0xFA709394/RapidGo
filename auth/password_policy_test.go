package auth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/auth"
)

func TestDefaultPasswordPolicy(t *testing.T) {
	policy := auth.DefaultPasswordPolicy()
	if err := policy.Validate("Abcdefg1"); err != nil {
		t.Fatal(err)
	}
	if err := policy.Validate("Äbcdefg1"); err != nil {
		t.Fatalf("Unicode upper should pass: %v", err)
	}
	tests := map[string]string{
		"Ab1":      "min_length",
		"abcdefg1": "upper",
		"ABCDEFG1": "lower",
		"Abcdefgh": "digit",
	}
	for password, rule := range tests {
		err := policy.Validate(password)
		var ruleErr *auth.PasswordRuleError
		if !errors.Is(err, auth.ErrWeakPassword) || !errors.As(err, &ruleErr) || ruleErr.Rule != rule {
			t.Fatalf("password %q error = %#v, want %s", password, err, rule)
		}
	}
}

func TestPasswordPolicySymbolAndLength(t *testing.T) {
	policy := auth.PasswordPolicy{MinLength: 8, RequireUpper: true, RequireLower: true, RequireDigit: true, RequireSymbol: true}
	if err := policy.Validate("Abcdefg1!"); err != nil {
		t.Fatal(err)
	}
	var ruleErr *auth.PasswordRuleError
	if err := policy.Validate("Abcdefg1"); !errors.As(err, &ruleErr) || ruleErr.Rule != "symbol" {
		t.Fatalf("symbol error = %#v", err)
	}
	if err := (auth.PasswordPolicy{MinLength: 8}).Validate("密码密码密码密码密码密码密码密码"); err != nil {
		t.Fatalf("Unicode length should count characters: %v", err)
	}
	if err := policy.Validate(strings.Repeat("x", 73)); !errors.Is(err, auth.ErrWeakPassword) {
		t.Fatalf("long password error = %v", err)
	}
}
