package auth

import (
	"context"

	"github.com/rapidgo/rapidgo/errorsx"
)

// CheckTenant 要求已认证主体具有租户；expected 非空时还强制完全匹配，防止跨租户访问。
func CheckTenant(ctx context.Context, expected string) error {
	principal, ok := PrincipalFrom(ctx)
	if !ok {
		return errorsx.New(errorsx.CodeUnauthorized, "unauthorized")
	}
	if principal.TenantID == "" {
		return errorsx.New(errorsx.CodeForbidden, "tenant required")
	}
	if expected != "" && principal.TenantID != expected {
		return errorsx.New(errorsx.CodeForbidden, "tenant mismatch")
	}
	return nil
}
