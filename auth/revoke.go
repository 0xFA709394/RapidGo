package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrInvalidTokenID 表示撤销或查询时缺少 JWT ID。
var ErrInvalidTokenID = errors.New("auth: token ID required")

// TokenRevoker 管理已撤销 JWT，可由 Redis、数据库或其他共享存储实现。
type TokenRevoker interface {
	Revoke(ctx context.Context, tokenID string, ttl time.Duration) error
	Revoked(ctx context.Context, tokenID string) (bool, error)
}

// RedisTokenRevoker 使用带 TTL 的 Redis key 保存撤销 JTI，适合多实例认证。
type RedisTokenRevoker struct {
	client redis.UniversalClient
	prefix string
}

// NewRedisTokenRevoker 创建 Redis 撤销器，默认前缀 rapidgo:jwt:revoked:。
func NewRedisTokenRevoker(client redis.UniversalClient, prefix string) (*RedisTokenRevoker, error) {
	if client == nil {
		return nil, errors.New("auth: nil token revoker client")
	}
	if prefix == "" {
		prefix = "rapidgo:jwt:revoked:"
	}
	return &RedisTokenRevoker{client: client, prefix: prefix}, nil
}

// Revoke 在 TTL 内撤销 tokenID；TTL 应与 Token 剩余有效期一致。
func (r *RedisTokenRevoker) Revoke(ctx context.Context, tokenID string, ttl time.Duration) error {
	if tokenID == "" {
		return ErrInvalidTokenID
	}
	if ttl <= 0 {
		return errors.New("auth: revocation TTL must be positive")
	}
	if err := r.client.Set(ctx, r.key(tokenID), "1", ttl).Err(); err != nil {
		return fmt.Errorf("auth: revoke token: %w", err)
	}
	return nil
}

// Revoked 查询 tokenID 是否已撤销。
func (r *RedisTokenRevoker) Revoked(ctx context.Context, tokenID string) (bool, error) {
	if tokenID == "" {
		return false, ErrInvalidTokenID
	}
	count, err := r.client.Exists(ctx, r.key(tokenID)).Result()
	if err != nil {
		return false, fmt.Errorf("auth: check revoked token: %w", err)
	}
	return count > 0, nil
}

func (r *RedisTokenRevoker) key(tokenID string) string {
	hash := sha256.Sum256([]byte(tokenID))
	return r.prefix + hex.EncodeToString(hash[:])
}
