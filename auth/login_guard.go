package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

// ErrLoginLocked 表示账号因连续失败处于临时锁定期。
var ErrLoginLocked = errors.New("auth: login temporarily locked")

// LoginLockError 携带客户端可等待的剩余锁定时间。
type LoginLockError struct {
	RetryAfter time.Duration
}

func (e *LoginLockError) Error() string { return ErrLoginLocked.Error() }
func (e *LoginLockError) Unwrap() error { return ErrLoginLocked }

// LoginGuardOptions 配置登录失败阈值、计数窗口和锁定时长。默认各 5 次、15 分钟。
type LoginGuardOptions struct {
	MaxAttempts int
	Window      time.Duration
	Lockout     time.Duration
	Prefix      string
	FailOpen    bool
	Metrics     *metrics.Metrics
}

// LoginGuard 使用 Redis 在多实例间共享登录失败计数和锁定状态。
type LoginGuard struct {
	client      *redisx.Client
	maxAttempts int
	window      time.Duration
	lockout     time.Duration
	prefix      string
	failOpen    bool
	metrics     *metrics.Metrics
}

// NewLoginGuard 创建登录防暴力破解守卫。
func NewLoginGuard(client *redisx.Client, opts LoginGuardOptions) (*LoginGuard, error) {
	if client == nil {
		return nil, errors.New("auth: nil login guard client")
	}
	if opts.MaxAttempts < 0 || opts.Window < 0 || opts.Lockout < 0 {
		return nil, errors.New("auth: login guard options must not be negative")
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 5
	}
	if opts.Window == 0 {
		opts.Window = 15 * time.Minute
	}
	if opts.Lockout == 0 {
		opts.Lockout = 15 * time.Minute
	}
	if opts.Prefix == "" {
		opts.Prefix = "rapidgo:login-guard:"
	}
	return &LoginGuard{client: client, maxAttempts: opts.MaxAttempts, window: opts.Window, lockout: opts.Lockout, prefix: opts.Prefix, failOpen: opts.FailOpen, metrics: opts.Metrics}, nil
}

// Check 检查账号是否已锁定，返回带 RetryAfter 的 LoginLockError。
func (g *LoginGuard) Check(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	ttl, err := g.client.PTTL(ctx, g.key(userID, "lock")).Result()
	if err != nil {
		return g.allowFailure(fmt.Errorf("auth: check login lock: %w", err))
	}
	if ttl == -2 {
		return nil
	}
	if ttl < 0 {
		ttl = g.lockout
	}
	g.metrics.RecordAuthEvent("locked")
	return &LoginLockError{RetryAfter: ttl}
}

const loginFailureScript = `
if redis.call('EXISTS', KEYS[2]) == 1 then
  return {1, redis.call('PTTL', KEYS[2])}
end
local current = redis.call('INCR', KEYS[1])
if current == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
if current >= tonumber(ARGV[2]) then
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  redis.call('DEL', KEYS[1])
  return {1, redis.call('PTTL', KEYS[2])}
end
return {0, redis.call('PTTL', KEYS[1])}
`

// Fail 记录一次失败；达到阈值后锁定并返回 LoginLockError。
func (g *LoginGuard) Fail(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	g.metrics.RecordAuthEvent("failed")
	result, err := g.client.Eval(ctx, loginFailureScript, []string{g.key(userID, "failures"), g.key(userID, "lock")},
		g.window.Milliseconds(), g.maxAttempts, g.lockout.Milliseconds()).Int64Slice()
	if err != nil {
		return g.allowFailure(fmt.Errorf("auth: record login failure: %w", err))
	}
	if result[0] == 1 {
		ttl := time.Duration(result[1]) * time.Millisecond
		if ttl < 0 {
			ttl = g.lockout
		}
		g.metrics.RecordAuthEvent("locked")
		return &LoginLockError{RetryAfter: ttl}
	}
	return nil
}

// Succeed 清除失败计数和锁定状态。
func (g *LoginGuard) Succeed(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	if err := g.client.Del(ctx, g.key(userID, "failures"), g.key(userID, "lock")).Err(); err != nil {
		return g.allowFailure(fmt.Errorf("auth: clear login failures: %w", err))
	}
	g.metrics.RecordAuthEvent("succeeded")
	return nil
}

func (g *LoginGuard) allowFailure(err error) error {
	g.metrics.RecordAuthEvent("error")
	if g.failOpen {
		return nil
	}
	return err
}

func (g *LoginGuard) key(userID, kind string) string {
	digest := sha256.Sum256([]byte(userID))
	return g.prefix + kind + ":" + hex.EncodeToString(digest[:])
}
