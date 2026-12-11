package auth

import (
	"errors"
	"strings"

	"github.com/rapidgo/rapidgo/jwt"

	"github.com/rapidgo/rapidgo/errorsx"
)

// TokenKeyring 是不可变的 JWT 验签密钥集合，按标准 kid 选择 HS 系列密钥。
// 构建后可并发使用；轮换时创建新集合并保留旧密钥至旧 Token 过期。
type TokenKeyring struct {
	keys map[string]string
}

// NewTokenKeyring 创建验签密钥集合。key ID 和密钥都不能为空，输入 map 会被复制。
func NewTokenKeyring(keys map[string]string) (*TokenKeyring, error) {
	if len(keys) == 0 {
		return nil, errors.New("auth: at least one JWT key required")
	}
	cloned := make(map[string]string, len(keys))
	for keyID, secret := range keys {
		if strings.TrimSpace(keyID) == "" || strings.TrimSpace(secret) == "" {
			return nil, errors.New("auth: JWT key ID and secret are required")
		}
		cloned[keyID] = secret
	}
	return &TokenKeyring{keys: cloned}, nil
}

// SignTokenWithKeyID 使用 HS256 签发带 kid 的 JWT，供 TokenKeyring 验签。
func SignTokenWithKeyID(keyID, secret string, claims jwt.Claims) (string, error) {
	if strings.TrimSpace(keyID) == "" || strings.TrimSpace(secret) == "" {
		return "", errors.New("auth: JWT key ID and secret are required")
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = keyID
	return token.SignedString([]byte(secret))
}

// ParseToken 按 kid 验签，并执行与 ParseTokenWithOptions 相同的声明和主体校验。
func (r *TokenKeyring) ParseToken(token string, opts TokenOptions) (*Claims, error) {
	if r == nil || len(r.keys) == 0 {
		return nil, errorsx.New(errorsx.CodeUnauthorized, "JWT keyring unavailable")
	}
	return parseTokenWithKeyFunc(token, opts, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errorsx.New(errorsx.CodeUnauthorized, "unexpected signing method")
		}
		keyID, ok := t.Header["kid"].(string)
		if !ok || strings.TrimSpace(keyID) == "" {
			return nil, errorsx.New(errorsx.CodeUnauthorized, "token key ID required")
		}
		secret, ok := r.keys[keyID]
		if !ok {
			return nil, errorsx.New(errorsx.CodeUnauthorized, "unknown token key ID")
		}
		return []byte(secret), nil
	})
}
