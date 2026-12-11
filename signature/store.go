package signature

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisNonceStore 使用 SET NX 实现多实例共享的 nonce 防重放。
type RedisNonceStore struct {
	rdb    redis.UniversalClient
	prefix string
}

// NewRedisNonceStore 创建 Redis nonce 存储；prefix 默认 "signature:nonce:"。
func NewRedisNonceStore(rdb redis.UniversalClient, prefix string) *RedisNonceStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "signature:nonce:"
	}
	return &RedisNonceStore{rdb: rdb, prefix: prefix}
}

// Use 原子登记 nonce；已存在返回 false。
func (s *RedisNonceStore) Use(ctx context.Context, nonce string, ttl time.Duration) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, errors.New("signature: redis client required")
	}
	if nonce == "" || ttl <= 0 {
		return false, errors.New("signature: nonce and ttl required")
	}
	ok, err := s.rdb.SetNX(ctx, s.prefix+nonce, "1", ttl).Result()
	if err != nil {
		return false, err
	}
	return ok, nil
}
