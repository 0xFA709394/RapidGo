package tenancy

import (
	"net/http"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
)

// Middleware 把已认证主体的 TenantID 注入请求 context，供 GORM 插件自动隔离。
// 应放在 JWT/API Key 认证之后；是否强制要求租户仍由 httpx/middleware.RequireTenant 决定。
func Middleware() httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if principal, ok := auth.PrincipalFrom(r.Context()); ok && principal.TenantID != "" {
				r = r.WithContext(WithTenant(r.Context(), principal.TenantID))
			}
			next.ServeHTTP(w, r)
		})
	}
}
