package middleware

import (
	"net/http"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Require 要求当前请求满足角色权限策略，应在 JWT 或自定义认证中间件之后使用。
func Require(requirement auth.Requirement) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := auth.Check(r.Context(), requirement); err != nil {
				e := errorsx.From(err)
				_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireRoles 要求至少具备一个指定角色；角色 "*" 可匹配全部角色要求。
func RequireRoles(roles ...string) httpx.Middleware {
	return Require(auth.Requirement{Roles: roles})
}

// RequirePermissions 要求同时具备全部指定权限；权限 "*" 可匹配全部权限要求。
func RequirePermissions(permissions ...string) httpx.Middleware {
	return Require(auth.Requirement{Permissions: permissions})
}

// RequireAnyPermissions 要求至少具备一个指定权限。
func RequireAnyPermissions(permissions ...string) httpx.Middleware {
	return Require(auth.Requirement{AnyPermissions: permissions})
}
