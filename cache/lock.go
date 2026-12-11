package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
)

// RedisLocker 基于 Redis 的分布式锁（SET NX EX 获取 + Lua 校验释放），
// 实现 cronx.Locker 接口（结构化类型，无需互相 import）。
type RedisLocker struct {
	Client *Client
	Prefix string // 键前缀，默认 "rapidgo:lock:"
	leases sync.Map
}

// ErrLockNotHeld 表示锁已过期、被释放或被其他持有者替换。
var ErrLockNotHeld = errors.New("cache: lock not held")

// RedisLease 是带私有 token 的 Redis 锁租约，可安全续约和幂等释放。
type RedisLease struct {
	client *Client
	locker *RedisLocker
	key    string
	token  string
	once   sync.Once
}

// Acquire 尝试获取名为 name 的锁；获取成功返回释放函数。
// ttl 到期自动释放，防止持有者宕机造成死锁。
func (l *RedisLocker) Acquire(ctx context.Context, name string, ttl time.Duration) (release func(), ok bool, err error) {
	lease, ok, err := l.AcquireLease(ctx, name, ttl)
	if err != nil || !ok {
		return nil, ok, err
	}
	return lease.Release, true, nil
}

// AcquireLease 获取可续约锁租约，实现 cronx.LeaseLocker 的结构化接口。
func (l *RedisLocker) AcquireLease(ctx context.Context, name string, ttl time.Duration) (*RedisLease, bool, error) {
	if l.Client == nil {
		return nil, false, errors.New("cache: locker client is nil")
	}
	if name == "" {
		return nil, false, errors.New("cache: lock name required")
	}
	if ttl <= 0 {
		return nil, false, errors.New("cache: lock TTL must be positive")
	}
	if ttl < time.Millisecond {
		return nil, false, errors.New("cache: lock TTL must be at least 1ms")
	}
	prefix := l.Prefix
	if prefix == "" {
		prefix = "rapidgo:lock:"
	}
	key := prefix + name
	lease := &RedisLease{client: l.Client, locker: l, key: key, token: uuid.NewString()}
	got, err := l.Client.Raw().SetNX(ctx, key, lease.token, ttl).Result()
	if err != nil {
		return nil, false, fmt.Errorf("cache: lock %s: %w", key, err)
	}
	if !got {
		return nil, false, nil
	}
	l.leases.Store(key, lease)
	return lease, true, nil
}

// Renew 延长当前 Acquire 获取的命名锁 TTL，供 cronx 自动续约接口使用。
func (l *RedisLocker) Renew(ctx context.Context, name string, ttl time.Duration) error {
	prefix := l.Prefix
	if prefix == "" {
		prefix = "rapidgo:lock:"
	}
	value, ok := l.leases.Load(prefix + name)
	if !ok {
		return ErrLockNotHeld
	}
	return value.(*RedisLease).Renew(ctx, ttl)
}

// Renew 在 token 仍匹配时原子延长 TTL；锁已丢失时返回 ErrLockNotHeld。
func (l *RedisLease) Renew(ctx context.Context, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("cache: lock TTL must be positive")
	}
	if ttl < time.Millisecond {
		return errors.New("cache: lock TTL must be at least 1ms")
	}
	result, err := l.client.Raw().Eval(ctx, renewScript, []string{l.key}, l.token, ttl.Milliseconds()).Int64()
	if err != nil {
		return fmt.Errorf("cache: renew lock %s: %w", l.key, err)
	}
	if result != 1 {
		return ErrLockNotHeld
	}
	return nil
}

// Release 使用独立短超时释放锁，并通过 token 防止误删其他持有者的锁。
func (l *RedisLease) Release() {
	l.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = l.client.Raw().Eval(ctx, unlockScript, []string{l.key}, l.token).Result()
		if l.locker != nil {
			l.locker.leases.CompareAndDelete(l.key, l)
		}
	})
}

const unlockScript = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

const renewScript = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0
`

// HealthCheck 连接探活（实现健康检查接口，供 /readyz 聚合）。
func (c *Client) HealthCheck(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.rdb.Ping(pingCtx).Err()
}
