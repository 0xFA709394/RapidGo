package middleware

import (
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
)

// DefaultTokenCookieName 是默认 JWT Cookie 名称。
const DefaultTokenCookieName = "rapidgo_token"

// JWTCookie 优先校验 Bearer Token，未提供时从 HttpOnly Cookie 读取 JWT。
func JWTCookie(secret, name string) httpx.Middleware {
	return jwtWithTokenExtractor(secret, nil, cookieToken(name))
}

// JWTCookieWithRevoker 在 Cookie/Bearer JWT 认证后检查 JTI 撤销状态。
func JWTCookieWithRevoker(secret, name string, revoker auth.TokenRevoker) httpx.Middleware {
	if revoker == nil {
		return JWTWithRevoker(secret, nil)
	}
	return jwtWithTokenExtractor(secret, revoker, cookieToken(name))
}

// JWTCookieWithKeyring 使用 kid 多密钥校验 Bearer 或 HttpOnly Cookie JWT，支持平滑轮换。
// Bearer 优先，Cookie 名称、声明校验和撤销语义与现有 Cookie 中间件一致。
func JWTCookieWithKeyring(keys *auth.TokenKeyring, name string, opts auth.TokenOptions, revoker auth.TokenRevoker) httpx.Middleware {
	return jwtWithParser(func(token string) (*Claims, error) {
		return keys.ParseToken(token, opts)
	}, revoker, cookieToken(name))
}

// SetTokenCookie 写入 HttpOnly、SameSite=Strict 的 JWT Cookie。ttl<=0 表示会话 Cookie。
// 生产 HTTPS 应传 secure=true；本地 HTTP 开发可传 false。
func SetTokenCookie(w http.ResponseWriter, name, token string, ttl time.Duration, secure bool) {
	if name == "" {
		name = DefaultTokenCookieName
	}
	cookie := &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
	if ttl > 0 {
		cookie.MaxAge = int(ttl.Seconds())
		cookie.Expires = time.Now().Add(ttl)
	}
	http.SetCookie(w, cookie)
}

// ClearTokenCookie 清除同名 JWT Cookie，浏览器属性必须与设置时一致。
func ClearTokenCookie(w http.ResponseWriter, name string, secure bool) {
	if name == "" {
		name = DefaultTokenCookieName
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

func cookieToken(name string) func(*http.Request) string {
	if name == "" {
		name = DefaultTokenCookieName
	}
	return func(r *http.Request) string {
		if token := bearerToken(r); token != "" {
			return token
		}
		cookie, err := r.Cookie(name)
		if err != nil {
			return ""
		}
		return cookie.Value
	}
}
