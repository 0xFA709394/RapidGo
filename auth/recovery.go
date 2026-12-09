package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrInvalidRecoveryCode 表示恢复码不存在、已使用、已撤销或已过期。
var ErrInvalidRecoveryCode = errors.New("auth: invalid recovery code")

// RecoveryCodeStore 保存恢复码摘要并保证一次性原子消费。
type RecoveryCodeStore interface {
	Save(ctx context.Context, hashes []string, ttl time.Duration) error
	Consume(ctx context.Context, hash string) (bool, error)
	Revoke(ctx context.Context, hash string) error
}

// GenerateRecoveryCodes 生成指定数量的 128 位恢复码及应持久化的 SHA-256 摘要。
// count<=0 默认 8，最多 20；明文只应在生成时展示一次。
func GenerateRecoveryCodes(count int) (codes, hashes []string, err error) {
	if count <= 0 {
		count = 8
	}
	if count > 20 {
		return nil, nil, errors.New("auth: recovery code count must not exceed 20")
	}
	codes = make([]string, 0, count)
	hashes = make([]string, 0, count)
	seen := map[string]bool{}
	for len(codes) < count {
		code, err := RandomTokenSize(16)
		if err != nil {
			return nil, nil, err
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		codes = append(codes, code)
		hashes = append(hashes, HashToken(code))
	}
	return codes, hashes, nil
}

// ConsumeRecoveryCode 原子消费一枚恢复码，复用或未知恢复码返回 ErrInvalidRecoveryCode。
func ConsumeRecoveryCode(ctx context.Context, store RecoveryCodeStore, code string) error {
	if store == nil {
		return errors.New("auth: recovery code store required")
	}
	if code == "" {
		return ErrInvalidRecoveryCode
	}
	consumed, err := store.Consume(ctx, HashToken(code))
	if err != nil {
		return err
	}
	if !consumed {
		return ErrInvalidRecoveryCode
	}
	return nil
}

// RevokeRecoveryCode 主动撤销一枚恢复码，重复撤销返回 nil。
func RevokeRecoveryCode(ctx context.Context, store RecoveryCodeStore, code string) error {
	if store == nil {
		return errors.New("auth: recovery code store required")
	}
	if code == "" {
		return ErrInvalidRecoveryCode
	}
	return store.Revoke(ctx, HashToken(code))
}

// RedisRecoveryCodeStore 使用带可选 TTL 的 Redis key 保存恢复码摘要。
type RedisRecoveryCodeStore struct {
	client redis.UniversalClient
	prefix string
}

// NewRedisRecoveryCodeStore 创建恢复码存储，默认前缀 rapidgo:recovery:。
func NewRedisRecoveryCodeStore(client redis.UniversalClient, prefix string) (*RedisRecoveryCodeStore, error) {
	if client == nil {
		return nil, errors.New("auth: nil recovery code client")
	}
	if prefix == "" {
		prefix = "rapidgo:recovery:"
	}
	return &RedisRecoveryCodeStore{client: client, prefix: prefix}, nil
}

// Save 批量保存摘要；ttl<=0 表示不过期。
func (s *RedisRecoveryCodeStore) Save(ctx context.Context, hashes []string, ttl time.Duration) error {
	if len(hashes) == 0 {
		return errors.New("auth: recovery code hashes required")
	}
	pipe := s.client.Pipeline()
	for _, hash := range hashes {
		if hash == "" {
			return errors.New("auth: empty recovery code hash")
		}
		pipe.Set(ctx, s.prefix+hash, "1", ttl)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("auth: save recovery codes: %w", err)
	}
	return nil
}

var consumeRecoveryScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// Consume 原子检查并删除，保证并发使用时最多一个请求成功。
func (s *RedisRecoveryCodeStore) Consume(ctx context.Context, hash string) (bool, error) {
	result, err := consumeRecoveryScript.Run(ctx, s.client, []string{s.prefix + hash}).Int()
	if err != nil {
		return false, fmt.Errorf("auth: consume recovery code: %w", err)
	}
	return result == 1, nil
}

// Revoke 删除恢复码摘要。
func (s *RedisRecoveryCodeStore) Revoke(ctx context.Context, hash string) error {
	if err := s.client.Del(ctx, s.prefix+hash).Err(); err != nil {
		return fmt.Errorf("auth: revoke recovery code: %w", err)
	}
	return nil
}
