package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// APIKey 校验 X-API-Key 并将服务身份写入统一 Principal，可与 Require 权限中间件组合。
func APIKey(authenticator auth.APIKeyAuthenticator) httpx.Middleware {
	return APIKeyHeader("X-API-Key", authenticator)
}

// APIKeyHeader 校验指定 Header 中的 API Key。认证器返回其他错误时按依赖不可用处理。
func APIKeyHeader(header string, authenticator auth.APIKeyAuthenticator) httpx.Middleware {
	if header == "" {
		header = "X-API-Key"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if authenticator == nil {
				writeAPIKeyError(w, errorsx.New(errorsx.CodeUnavailable, "API key authenticator unavailable"))
				return
			}
			principal, err := authenticator(r.Context(), r.Header.Get(header))
			if err != nil {
				if errors.Is(err, auth.ErrInvalidAPIKey) {
					writeAPIKeyError(w, errorsx.New(errorsx.CodeUnauthorized, "invalid API key"))
				} else {
					writeAPIKeyError(w, errorsx.Wrap(err, errorsx.CodeUnavailable, "API key authentication failed"))
				}
				return
			}
			if strings.TrimSpace(principal.UserID) == "" {
				writeAPIKeyError(w, errorsx.New(errorsx.CodeUnauthorized, "invalid API key"))
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), principal)))
		})
	}
}

func writeAPIKeyError(w http.ResponseWriter, err error) {
	e := errorsx.From(err)
	_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
}
