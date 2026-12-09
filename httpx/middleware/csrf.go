package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

var (
	ErrCSRFInvalid = errors.New("middleware: invalid CSRF token")
	ErrCSRFExpired = errors.New("middleware: CSRF token expired")
)

// CSRFOptions 配置双提交 Cookie 名称、Header 名称和有效期。
type CSRFOptions struct {
	CookieName string
	HeaderName string
	TTL        time.Duration
}

// CSRF 对 POST/PUT/PATCH/DELETE 等写方法验证签名双提交令牌，安全方法自动放行。
func CSRF(secret string, opts CSRFOptions) httpx.Middleware {
	if opts.CookieName == "" {
		opts.CookieName = "rapidgo_csrf"
	}
	if opts.HeaderName == "" {
		opts.HeaderName = "X-CSRF-Token"
	}
	if opts.TTL <= 0 {
		opts.TTL = 8 * time.Hour
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if csrfSafeMethod(r.Method) {
				next.ServeHTTP(w, r)
				return
			}
			cookie, err := r.Cookie(opts.CookieName)
			provided := r.Header.Get(opts.HeaderName)
			if secret == "" || err != nil || provided == "" || !hmac.Equal([]byte(cookie.Value), []byte(provided)) || VerifyCSRFToken(secret, provided, opts.TTL) != nil {
				_ = httpx.WriteEnvelope(w, http.StatusForbidden, errorsx.CodeForbidden, "CSRF token mismatch", nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SetCSRFCookie 生成并写入供 JavaScript 读取的签名双提交 Cookie，返回同一令牌供
// 前端放入 X-CSRF-Token。Cookie 必须非 HttpOnly 才能使用双提交模式。
func SetCSRFCookie(w http.ResponseWriter, secret, name string, ttl time.Duration, secure bool) (string, error) {
	if name == "" {
		name = "rapidgo_csrf"
	}
	token, err := SignCSRFToken(secret, time.Now())
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
	return token, nil
}

// SignCSRFToken 生成 issuedAt 对应的 timestamp.random.signature 令牌。
func SignCSRFToken(secret string, issuedAt time.Time) (string, error) {
	if secret == "" {
		return "", errors.New("middleware: CSRF secret required")
	}
	random, err := auth.RandomTokenSize(16)
	if err != nil {
		return "", err
	}
	timestamp := strconv.FormatInt(issuedAt.Unix(), 10)
	payload := timestamp + "." + random
	return payload + "." + csrfSignature(secret, payload), nil
}

// VerifyCSRFToken 校验令牌签名、格式和有效期，过期及过远未来时间均拒绝。
func VerifyCSRFToken(secret, token string, ttl time.Duration) error {
	if secret == "" {
		return ErrCSRFInvalid
	}
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return ErrCSRFInvalid
	}
	provided, err := hex.DecodeString(parts[2])
	if err != nil || len(provided) != sha256.Size {
		return ErrCSRFInvalid
	}
	expected, err := hex.DecodeString(csrfSignature(secret, parts[0]+"."+parts[1]))
	if err != nil || !hmac.Equal(provided, expected) {
		return ErrCSRFInvalid
	}
	issuedAt, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return ErrCSRFInvalid
	}
	age := time.Since(time.Unix(issuedAt, 0))
	if age > ttl || age < -ttl {
		return ErrCSRFExpired
	}
	return nil
}

func csrfSignature(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func csrfSafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}
