package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/redisx"
)

// VerificationPurpose 隔离不同业务流程的数字验证码，防止跨用途复用。
type VerificationPurpose string

const (
	VerificationRegistration  VerificationPurpose = "registration"
	VerificationPasswordReset VerificationPurpose = "password_reset"
	VerificationEmailChange   VerificationPurpose = "email_change"
)

// ErrInvalidVerificationCode 表示验证码错误、已使用、已撤销或已过期。
var ErrInvalidVerificationCode = errors.New("auth: invalid verification code")

// VerificationStore 保存验证码摘要和对应用户，Consume 必须原子一次性执行。
type VerificationStore interface {
	Save(ctx context.Context, key, userID string, ttl time.Duration) error
	Consume(ctx context.Context, key string) (string, error)
	Revoke(ctx context.Context, key string) error
}

// VerificationManager 签发并验证 6 位数字验证码。
type VerificationManager struct {
	store VerificationStore
	ttl   time.Duration
}

// NewVerificationManager 创建验证码管理器，默认 10 分钟有效。
func NewVerificationManager(store VerificationStore, ttl time.Duration) (*VerificationManager, error) {
	if store == nil {
		return nil, errors.New("auth: verification store required")
	}
	if ttl < 0 {
		return nil, errors.New("auth: verification TTL must not be negative")
	}
	if ttl == 0 {
		ttl = 10 * time.Minute
	}
	return &VerificationManager{store: store, ttl: ttl}, nil
}

// Issue 为用途和用户签发 6 位数字验证码。
func (m *VerificationManager) Issue(ctx context.Context, purpose VerificationPurpose, userID string) (string, error) {
	if purpose == "" || userID == "" {
		return "", errors.New("auth: verification purpose and user ID required")
	}
	if invalidator, ok := m.store.(interface {
		RevokeAll(ctx context.Context, purpose VerificationPurpose, userID string) error
	}); ok {
		if err := invalidator.RevokeAll(ctx, purpose, userID); err != nil {
			return "", err
		}
	}
	value, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("auth: generate verification code: %w", err)
	}
	code := fmt.Sprintf("%06d", value.Int64())
	if err := m.store.Save(ctx, verificationKey(purpose, code), userID, m.ttl); err != nil {
		return "", err
	}
	return code, nil
}

// Verify 原子消费验证码并返回对应用户 ID，任何失败统一为 ErrInvalidVerificationCode。
func (m *VerificationManager) Verify(ctx context.Context, purpose VerificationPurpose, code string) (string, error) {
	if purpose == "" || code == "" {
		return "", ErrInvalidVerificationCode
	}
	userID, err := m.store.Consume(ctx, verificationKey(purpose, code))
	if err != nil {
		if errors.Is(err, redisx.Nil) {
			return "", ErrInvalidVerificationCode
		}
		return "", err
	}
	if userID == "" {
		return "", ErrInvalidVerificationCode
	}
	return userID, nil
}

// Revoke 主动撤销验证码，重复撤销返回 nil。
func (m *VerificationManager) Revoke(ctx context.Context, purpose VerificationPurpose, code string) error {
	if purpose == "" || code == "" {
		return ErrInvalidVerificationCode
	}
	return m.store.Revoke(ctx, verificationKey(purpose, code))
}

// RevokeAll 作废用户在某用途下的全部验证码，重发时自动调用。
func (m *VerificationManager) RevokeAll(ctx context.Context, purpose VerificationPurpose, userID string) error {
	invalidator, ok := m.store.(interface {
		RevokeAll(ctx context.Context, purpose VerificationPurpose, userID string) error
	})
	if !ok {
		return errors.New("auth: verification store does not support revoke all")
	}
	if purpose == "" || userID == "" {
		return errors.New("auth: verification purpose and user ID required")
	}
	return invalidator.RevokeAll(ctx, purpose, userID)
}

func verificationKey(purpose VerificationPurpose, code string) string {
	return string(purpose) + ":" + HashToken(code)
}

// RedisVerificationStore 使用带 TTL 的 Redis key 保存验证码摘要和用户 ID。
type RedisVerificationStore struct {
	client *redisx.Client
	prefix string
}

// NewRedisVerificationStore 创建验证码存储，默认前缀 rapidgo:verification:。
func NewRedisVerificationStore(client *redisx.Client, prefix string) (*RedisVerificationStore, error) {
	if client == nil {
		return nil, errors.New("auth: nil verification client")
	}
	if prefix == "" {
		prefix = "rapidgo:verification:"
	}
	return &RedisVerificationStore{client: client, prefix: prefix}, nil
}

const saveVerificationScript = `
if tonumber(ARGV[2]) > 0 then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
else
  redis.call('SET', KEYS[1], ARGV[1])
end
redis.call('SADD', KEYS[2], KEYS[1])
if tonumber(ARGV[2]) > 0 then
  redis.call('PEXPIRE', KEYS[2], ARGV[2])
end
return 1
`

// Save 保存用户 ID 和有效期，并维护用户+用途索引供重发作废旧码。
func (s *RedisVerificationStore) Save(ctx context.Context, key, userID string, ttl time.Duration) error {
	purpose := verificationPurposeFromKey(key)
	if err := s.client.Eval(ctx, saveVerificationScript, []string{s.prefix + key, s.indexKey(purpose, userID)}, userID, ttl.Milliseconds()).Err(); err != nil {
		return fmt.Errorf("auth: save verification code: %w", err)
	}
	return nil
}

const revokeAllVerificationScript = `
local members = redis.call('SMEMBERS', KEYS[1])
for _, key in ipairs(members) do
  redis.call('DEL', key)
end
redis.call('DEL', KEYS[1])
return #members
`

// RevokeAll 删除用户在某用途下的全部验证码和索引。
func (s *RedisVerificationStore) RevokeAll(ctx context.Context, purpose VerificationPurpose, userID string) error {
	if err := s.client.Eval(ctx, revokeAllVerificationScript, []string{s.indexKey(purpose, userID)}).Err(); err != nil {
		return fmt.Errorf("auth: revoke all verification codes: %w", err)
	}
	return nil
}

func (s *RedisVerificationStore) indexKey(purpose VerificationPurpose, userID string) string {
	return s.prefix + "index:" + string(purpose) + ":" + HashToken(userID)
}

func verificationPurposeFromKey(key string) VerificationPurpose {
	parts := strings.SplitN(key, ":", 2)
	return VerificationPurpose(parts[0])
}

const consumeVerificationScript = `
local value = redis.call('GET', KEYS[1])
if not value then return nil end
redis.call('DEL', KEYS[1])
return value
`

// Consume 原子读取并删除验证码，未找到时返回 redisx.Nil。
func (s *RedisVerificationStore) Consume(ctx context.Context, key string) (string, error) {
	value, err := s.client.Eval(ctx, consumeVerificationScript, []string{s.prefix + key}).Result()
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", redisx.Nil
	}
	return text, nil
}

// Revoke 删除验证码。
func (s *RedisVerificationStore) Revoke(ctx context.Context, key string) error {
	if err := s.client.Del(ctx, s.prefix+key).Err(); err != nil {
		return fmt.Errorf("auth: revoke verification code: %w", err)
	}
	return nil
}
