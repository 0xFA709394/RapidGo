package middleware

import (
	"net/http"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// RequireTenant 要求认证主体具有租户 ID，应在 JWT/API Key 后使用。
func RequireTenant() httpx.Middleware {
	return tenantRequirement("")
}

// RequireTenantParam 要求路由参数与认证主体租户完全一致，例如 /tenants/{tenant}/orders。
func RequireTenantParam(name string) httpx.Middleware {
	return tenantRequirement(name)
}

func tenantRequirement(param string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			expected := ""
			if param != "" {
				expected = r.PathValue(param)
			}
			if err := auth.CheckTenant(r.Context(), expected); err != nil {
				e := errorsx.From(err)
				_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
