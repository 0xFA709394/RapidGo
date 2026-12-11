package auth

import (
	"errors"
	"unicode"
	"unicode/utf8"

	"github.com/rapidgo/rapidgo/metrics"
)

// ErrWeakPassword 表示密码不满足强度策略。
var ErrWeakPassword = errors.New("auth: weak password")

// PasswordRuleError 携带未满足的规则，可用于稳定客户端提示。
type PasswordRuleError struct {
	Rule string
}

func (e *PasswordRuleError) Error() string { return "auth: password rule failed: " + e.Rule }
func (e *PasswordRuleError) Unwrap() error { return ErrWeakPassword }

// PasswordPolicy 定义密码强度。MinLength 按 Unicode 字符数计算，bcrypt 仍限制 72 字节。
type PasswordPolicy struct {
	MinLength     int
	RequireUpper  bool
	RequireLower  bool
	RequireDigit  bool
	RequireSymbol bool
	Metrics       *metrics.Metrics
}

// DefaultPasswordPolicy 返回至少 8 个字符且包含大小写字母和数字的默认策略。
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{MinLength: 8, RequireUpper: true, RequireLower: true, RequireDigit: true}
}

// Validate 校验密码并返回第一个未满足规则的 PasswordRuleError。
func (p PasswordPolicy) Validate(password string) error {
	if len(password) > 72 {
		return p.weak("max_72_bytes")
	}
	minLength := p.MinLength
	if minLength <= 0 {
		minLength = 8
	}
	if utf8.RuneCountInString(password) < minLength {
		return p.weak("min_length")
	}
	var upper, lower, digit, symbol bool
	for _, char := range password {
		switch {
		case unicode.IsUpper(char):
			upper = true
		case unicode.IsLower(char):
			lower = true
		case unicode.IsDigit(char):
			digit = true
		case unicode.IsPunct(char) || unicode.IsSymbol(char):
			symbol = true
		}
	}
	if p.RequireUpper && !upper {
		return p.weak("upper")
	}
	if p.RequireLower && !lower {
		return p.weak("lower")
	}
	if p.RequireDigit && !digit {
		return p.weak("digit")
	}
	if p.RequireSymbol && !symbol {
		return p.weak("symbol")
	}
	return nil
}

func (p PasswordPolicy) weak(rule string) error {
	p.Metrics.RecordAuthEvent("password_weak")
	return &PasswordRuleError{Rule: rule}
}
