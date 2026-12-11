package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

// ErrPasswordReused 表示新密码与历史密码相同。
var ErrPasswordReused = errors.New("auth: password reused")

// PasswordHistoryOptions 配置密码历史长度与保留时间。
type PasswordHistoryOptions struct {
	Limit   int
	TTL     time.Duration
	Prefix  string
	Metrics *metrics.Metrics
}

// PasswordHistory 使用 Redis 保存用户最近使用过的密码哈希。
// 哈希必须是 bcrypt/argon2 等慢哈希结果，不能保存明文。
type PasswordHistory struct {
	client  *redisx.Client
	limit   int
	ttl     time.Duration
	prefix  string
	metrics *metrics.Metrics
}

// NewPasswordHistory 创建密码历史存储。默认保留 5 条、365 天。
func NewPasswordHistory(client *redisx.Client, opts PasswordHistoryOptions) (*PasswordHistory, error) {
	if client == nil {
		return nil, errors.New("auth: nil password history client")
	}
	if opts.Limit < 0 || opts.TTL < 0 {
		return nil, errors.New("auth: password history options must not be negative")
	}
	if opts.Limit == 0 {
		opts.Limit = 5
	}
	if opts.TTL == 0 {
		opts.TTL = 365 * 24 * time.Hour
	}
	if opts.Prefix == "" {
		opts.Prefix = "rapidgo:password-history:"
	}
	return &PasswordHistory{client: client, limit: opts.Limit, ttl: opts.TTL, prefix: opts.Prefix, metrics: opts.Metrics}, nil
}

// Check 检查新密码哈希是否已在历史中；命中返回 ErrPasswordReused。
func (h *PasswordHistory) Check(ctx context.Context, userID, passwordHash string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	if passwordHash == "" {
		return errors.New("auth: password hash required")
	}
	result, err := h.client.Eval(ctx, `return redis.call('LRANGE', KEYS[1], 0, tonumber(ARGV[1])-1)`,
		[]string{h.key(userID)}, h.limit).Result()
	if err != nil {
		return fmt.Errorf("auth: read password history: %w", err)
	}
	values, _ := result.([]any)
	for _, item := range values {
		value, _ := item.(string)
		if subtle.ConstantTimeCompare([]byte(value), []byte(passwordHash)) == 1 {
			h.metrics.RecordAuthEvent("password_reused")
			return ErrPasswordReused
		}
	}
	return nil
}

// Add 记录一个已使用的密码哈希，并裁剪到 Limit。
func (h *PasswordHistory) Add(ctx context.Context, userID, passwordHash string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	if passwordHash == "" {
		return errors.New("auth: password hash required")
	}
	ttlSeconds := int64(h.ttl / time.Second)
	if ttlSeconds < 1 {
		ttlSeconds = 1
	}
	script := `
redis.call('LPUSH', KEYS[1], ARGV[1])
redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[2])-1)
redis.call('EXPIRE', KEYS[1], ARGV[3])
return 1`
	if _, err := h.client.Eval(ctx, script, []string{h.key(userID)}, passwordHash, h.limit, ttlSeconds).Result(); err != nil {
		return fmt.Errorf("auth: record password history: %w", err)
	}
	h.metrics.RecordAuthEvent("password_changed")
	return nil
}

func (h *PasswordHistory) key(userID string) string {
	return h.prefix + HashToken(userID)
}
