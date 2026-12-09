package auth

import (
	"context"
	"errors"
	"time"
)

// ErrInvalidAPIKey 表示 API Key 缺失、未知或已撤销。
var ErrInvalidAPIKey = errors.New("auth: invalid API key")

// APIKeyAuthenticator 将 API Key 解析为统一认证主体，可由数据库或 Redis 实现。
type APIKeyAuthenticator func(ctx context.Context, key string) (Principal, error)

// GenerateAPIKey 生成带前缀的高熵 API Key 及应持久化的 SHA-256 摘要。
// 完整 key 只在创建时返回一次，prefix 为空时为 ak，允许 1～16 位字母、数字或下划线。
func GenerateAPIKey(prefix string) (key, hash string, err error) {
	if prefix == "" {
		prefix = "ak"
	}
	if len(prefix) > 16 {
		return "", "", errors.New("auth: API key prefix must be 1-16 characters")
	}
	for _, char := range prefix {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '_' {
			return "", "", errors.New("auth: API key prefix contains invalid character")
		}
	}
	token, err := RandomToken()
	if err != nil {
		return "", "", err
	}
	key = prefix + "_" + token
	return key, HashToken(key), nil
}

// StaticAPIKey 是静态服务账号凭据。ExpiresAt 为零表示不过期，到达过期时间后密钥无效。
type StaticAPIKey struct {
	Principal Principal
	ExpiresAt time.Time
}

// NewStaticAPIKeys 创建只保存摘要的静态 API Key 认证器，适合少量永久服务账号。
// 生产动态轮换或撤销场景应通过 APIKeyAuthenticator 接数据库。
func NewStaticAPIKeys(keys map[string]Principal) (APIKeyAuthenticator, error) {
	entries := make(map[string]StaticAPIKey, len(keys))
	for key, principal := range keys {
		entries[key] = StaticAPIKey{Principal: principal}
	}
	return NewStaticAPIKeysWithExpiration(entries)
}

// NewStaticAPIKeysWithExpiration 创建支持独立过期时间的静态 API Key 认证器。
// 完整密钥只用于初始化摘要索引，认证时每次检查对应 ExpiresAt。
func NewStaticAPIKeysWithExpiration(keys map[string]StaticAPIKey) (APIKeyAuthenticator, error) {
	if len(keys) == 0 {
		return nil, errors.New("auth: at least one API key required")
	}
	store, err := NewStaticAPIKeyStore(keys)
	if err != nil {
		return nil, err
	}
	return store.Authenticator(), nil
}

func clonePrincipal(principal Principal) Principal {
	principal.Roles = append([]string(nil), principal.Roles...)
	principal.Permissions = append([]string(nil), principal.Permissions...)
	return principal
}
