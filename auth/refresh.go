package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/rapidgo/rapidgo/metrics"
	"time"

	"github.com/rapidgo/rapidgo/redisx"
)

// ErrInvalidRefreshToken 表示 refresh token 不存在、已使用、已撤销或已过期。
var ErrInvalidRefreshToken = errors.New("auth: invalid refresh token")

// ErrRefreshTokenReuse 表示已消费的 refresh token 被再次使用；会同时匹配 ErrInvalidRefreshToken。
var ErrRefreshTokenReuse = fmt.Errorf("%w: reuse detected", ErrInvalidRefreshToken)

// RefreshStore 持久化 refresh token 摘要与主体。Consume 必须原子实现一次性读取并删除。
type RefreshStore interface {
	Save(ctx context.Context, tokenHash string, principal Principal, ttl time.Duration) error
	Consume(ctx context.Context, tokenHash string) (Principal, error)
	Revoke(ctx context.Context, tokenHash string) error
}

// TokenPair 是 Access Token 与一次性 Refresh Token 的登录响应。
type TokenPair struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	AccessExpiresIn  int64  `json:"access_expires_in"`
	RefreshExpiresIn int64  `json:"refresh_expires_in"`
}

// AccessTokenSigner 自定义 Access Token 签发，例如使用 kid 密钥轮换。
type AccessTokenSigner func(claims *Claims) (string, error)

// RefreshOptions 配置登录续期。默认 Access 15 分钟、Refresh 30 天。
// Signer 非空时 Secret 可留空；两者都为空会创建失败。
type RefreshOptions struct {
	Secret     string
	Signer     AccessTokenSigner
	Issuer     string
	AccessTTL  time.Duration
	RefreshTTL time.Duration
	Store      RefreshStore
	Sessions   *SessionRegistry
	Metrics    *metrics.Metrics
}

// RefreshManager 签发并原子轮换 Access/Refresh Token。
type RefreshManager struct {
	signer     AccessTokenSigner
	issuer     string
	accessTTL  time.Duration
	refreshTTL time.Duration
	store      RefreshStore
	sessions   *SessionRegistry
	metrics    *metrics.Metrics
}

// NewRefreshManager 创建续期管理器。
func NewRefreshManager(opts RefreshOptions) (*RefreshManager, error) {
	if opts.Secret == "" && opts.Signer == nil {
		return nil, errors.New("auth: JWT secret or access token signer required")
	}
	if opts.Store == nil {
		return nil, errors.New("auth: refresh store required")
	}
	if opts.AccessTTL < 0 || opts.RefreshTTL < 0 {
		return nil, errors.New("auth: token TTL must not be negative")
	}
	if opts.AccessTTL == 0 {
		opts.AccessTTL = 15 * time.Minute
	}
	if opts.RefreshTTL == 0 {
		opts.RefreshTTL = 30 * 24 * time.Hour
	}
	signer := opts.Signer
	if signer == nil {
		secret := opts.Secret
		signer = func(claims *Claims) (string, error) { return SignToken(secret, claims) }
	}
	return &RefreshManager{signer: signer, issuer: opts.Issuer, accessTTL: opts.AccessTTL, refreshTTL: opts.RefreshTTL, store: opts.Store, sessions: opts.Sessions, metrics: opts.Metrics}, nil
}

// Issue 为用户签发新的 Token Pair。
func (m *RefreshManager) Issue(ctx context.Context, userID string, roles, permissions []string) (TokenPair, error) {
	return m.issue(ctx, Principal{UserID: userID, Roles: roles, Permissions: permissions})
}

// IssueTenant 为指定租户用户签发 Token Pair，Refresh 轮换时保留 TenantID。
func (m *RefreshManager) IssueTenant(ctx context.Context, tenantID, userID string, roles, permissions []string) (TokenPair, error) {
	return m.issue(ctx, Principal{UserID: userID, TenantID: tenantID, Roles: roles, Permissions: permissions})
}

func (m *RefreshManager) issue(ctx context.Context, principal Principal) (TokenPair, error) {
	if principal.UserID == "" {
		return TokenPair{}, errors.New("auth: user ID required")
	}
	claims := NewClaims(m.issuer, principal.UserID, principal.Roles, principal.Permissions, m.accessTTL)
	if principal.TenantID != "" {
		claims = NewTenantClaims(m.issuer, principal.TenantID, principal.UserID, principal.Roles, principal.Permissions, m.accessTTL)
	}
	access, err := m.signer(claims)
	if err != nil {
		return TokenPair{}, err
	}
	refresh, err := RandomToken()
	if err != nil {
		return TokenPair{}, err
	}
	if m.sessions != nil {
		if err := m.sessions.Register(ctx, principal.UserID, claims.ID, m.accessTTL); err != nil {
			return TokenPair{}, err
		}
		if m.sessions.refreshStore != nil {
			if err := m.sessions.RegisterRefresh(ctx, principal.UserID, refresh, principal, m.refreshTTL); err != nil {
				return TokenPair{}, err
			}
		}
	}
	if m.sessions == nil || m.sessions.refreshStore == nil {
		if err := m.store.Save(ctx, HashToken(refresh), principal, m.refreshTTL); err != nil {
			return TokenPair{}, err
		}
	}
	return TokenPair{
		AccessToken: access, RefreshToken: refresh, TokenType: "Bearer",
		AccessExpiresIn: int64(m.accessTTL.Seconds()), RefreshExpiresIn: int64(m.refreshTTL.Seconds()),
	}, nil
}

// Refresh 原子消费旧 refresh token 并签发新 Token Pair，旧 token 不可再次使用。
func (m *RefreshManager) Refresh(ctx context.Context, refreshToken string) (TokenPair, error) {
	if refreshToken == "" {
		return TokenPair{}, ErrInvalidRefreshToken
	}
	principal, err := m.store.Consume(ctx, HashToken(refreshToken))
	if err != nil {
		if errors.Is(err, ErrRefreshTokenReuse) {
			m.metrics.RecordAuthEvent("refresh_reuse")
			if m.sessions != nil && principal.UserID != "" {
				_ = m.sessions.RevokeAll(ctx, principal.UserID)
			}
		}
		return TokenPair{}, err
	}
	m.metrics.RecordAuthEvent("refresh_rotated")
	return m.issue(ctx, principal)
}

// Revoke 主动撤销 refresh token；Access Token 仍需配合 TokenRevoker 单独撤销。
func (m *RefreshManager) Revoke(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return ErrInvalidRefreshToken
	}
	return m.store.Revoke(ctx, HashToken(refreshToken))
}

// RedisRefreshStore 使用带 TTL 的 Redis key 保存 refresh token 摘要。
type RedisRefreshStore struct {
	client *redisx.Client
	prefix string
}

// NewRedisRefreshStore 创建 Redis refresh 存储，默认前缀 rapidgo:jwt:refresh:。
func NewRedisRefreshStore(client *redisx.Client, prefix string) (*RedisRefreshStore, error) {
	if client == nil {
		return nil, errors.New("auth: nil refresh store client")
	}
	if prefix == "" {
		prefix = "rapidgo:jwt:refresh:"
	}
	return &RedisRefreshStore{client: client, prefix: prefix}, nil
}

// Save 保存主体 JSON 和 TTL。
func (s *RedisRefreshStore) Save(ctx context.Context, tokenHash string, principal Principal, ttl time.Duration) error {
	data, err := json.Marshal(principal)
	if err != nil {
		return fmt.Errorf("auth: encode refresh principal: %w", err)
	}
	if err := s.client.Set(ctx, s.prefix+tokenHash, data, ttl).Err(); err != nil {
		return fmt.Errorf("auth: save refresh token: %w", err)
	}
	return nil
}

const consumeRefreshScript = `
local value = redis.call('GET', KEYS[1])
if not value then
  local used = redis.call('GET', KEYS[2])
  if used then return {1, used} end
  return {0}
end
local ttl = redis.call('PTTL', KEYS[1])
redis.call('DEL', KEYS[1])
if ttl > 0 then redis.call('PSETEX', KEYS[2], ttl, value) end
return {0, value}
`

// Consume 通过 Lua 原子读取并删除，保证并发刷新只有一个请求成功。
func (s *RedisRefreshStore) Consume(ctx context.Context, tokenHash string) (Principal, error) {
	value, err := s.client.Eval(ctx, consumeRefreshScript,
		[]string{s.prefix + tokenHash, s.prefix + "used:" + tokenHash}).Result()
	if errors.Is(err, redisx.Nil) {
		return Principal{}, ErrInvalidRefreshToken
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: consume refresh token: %w", err)
	}
	parts, ok := value.([]any)
	if !ok || len(parts) == 0 {
		return Principal{}, ErrInvalidRefreshToken
	}
	reused, _ := parts[0].(int64)
	if reused == 0 && len(parts) < 2 {
		return Principal{}, ErrInvalidRefreshToken
	}
	data, _ := parts[1].(string)
	var principal Principal
	if err := json.Unmarshal([]byte(data), &principal); err != nil || principal.UserID == "" {
		return Principal{}, ErrInvalidRefreshToken
	}
	if reused == 1 {
		return principal, ErrRefreshTokenReuse
	}
	return principal, nil
}

// Revoke 删除 refresh token，重复撤销返回 nil。
func (s *RedisRefreshStore) Revoke(ctx context.Context, tokenHash string) error {
	if err := s.client.Del(ctx, s.prefix+tokenHash, s.prefix+"used:"+tokenHash).Err(); err != nil {
		return fmt.Errorf("auth: revoke refresh token: %w", err)
	}
	return nil
}
