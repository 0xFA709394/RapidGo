package cache

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// RedisLocker 基于 Redis 的分布式锁（SET NX EX 获取 + Lua 校验释放），
// 实现 cronx.Locker 接口（结构化类型，无需互相 import）。
type RedisLocker struct {
	Client *Client
	Prefix string // 键前缀，默认 "rapidgo:lock:"
}

// Acquire 尝试获取名为 name 的锁；获取成功返回释放函数。
// ttl 到期自动释放，防止持有者宕机造成死锁。
func (l *RedisLocker) Acquire(ctx context.Context, name string, ttl time.Duration) (release func(), ok bool, err error) {
	if l.Client == nil {
		return nil, false, errors.New("cache: locker client is nil")
	}
	prefix := l.Prefix
	if prefix == "" {
		prefix = "rapidgo:lock:"
	}
	key := prefix + name
	token := uuid.NewString()

	rdb := l.Client.Raw()
	got, err := rdb.SetNX(ctx, key, token, ttl).Result()
	if err != nil {
		return nil, false, fmt.Errorf("cache: lock %s: %w", key, err)
	}
	if !got {
		return nil, false, nil
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		// 释放时用独立短超时 ctx，不受业务 ctx 取消影响
		uctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		// Lua 原子校验 token 后删除，避免误删他人锁
		_, _ = rdb.Eval(uctx, unlockScript, []string{key}, token).Result()
	}, true, nil
}

const unlockScript = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`

// HealthCheck 连接探活（实现健康检查接口，供 /readyz 聚合）。
func (c *Client) HealthCheck(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.rdb.Ping(pingCtx).Err()
}
