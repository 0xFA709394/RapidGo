package im

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/redisx"
)

// PresenceStore 在线状态接口。
type PresenceStore interface {
	SetOnline(ctx context.Context, userID, nodeID string, ttl time.Duration) error
	SetOffline(ctx context.Context, userID string) error
	IsOnline(ctx context.Context, userID string) (bool, error)
}

// ---- 进程内实现（默认，适合单机部署与测试）----

type memoryPresence struct {
	mu sync.Mutex
	m  map[string]memoryEntry
}

type memoryEntry struct {
	nodeID  string
	expires time.Time
}

// NewMemoryPresence 创建进程内在线状态存储。
func NewMemoryPresence() PresenceStore {
	return &memoryPresence{m: map[string]memoryEntry{}}
}

func (p *memoryPresence) SetOnline(_ context.Context, userID, nodeID string, ttl time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m[userID] = memoryEntry{nodeID: nodeID, expires: time.Now().Add(ttl)}
	return nil
}

func (p *memoryPresence) SetOffline(_ context.Context, userID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.m, userID)
	return nil
}

func (p *memoryPresence) IsOnline(_ context.Context, userID string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[userID]
	if !ok {
		return false, nil
	}
	if time.Now().After(e.expires) {
		delete(p.m, userID)
		return false, nil
	}
	return true, nil
}

// ---- Redis 实现（多节点部署）----

// RedisPresence 基于 Redis 的在线状态存储（TTL 自动过期，靠心跳续期）。
type RedisPresence struct {
	rdb       *redisx.Client
	keyPrefix string
}

// NewRedisPresence 创建 Redis 在线状态存储。
func NewRedisPresence(rdb *redisx.Client) *RedisPresence {
	return &RedisPresence{rdb: rdb, keyPrefix: "im:presence:"}
}

func (p *RedisPresence) key(userID string) string { return p.keyPrefix + userID }

// SetOnline 写入并设置 TTL；续期由客户端连接心跳驱动（上层可周期调用）。
func (p *RedisPresence) SetOnline(ctx context.Context, userID, nodeID string, ttl time.Duration) error {
	return p.rdb.Set(ctx, p.key(userID), nodeID, ttl).Err()
}

// SetOffline 删除在线标记。
func (p *RedisPresence) SetOffline(ctx context.Context, userID string) error {
	return p.rdb.Del(ctx, p.key(userID)).Err()
}

// IsOnline 检查在线状态。
func (p *RedisPresence) IsOnline(ctx context.Context, userID string) (bool, error) {
	n, err := p.rdb.Exists(ctx, p.key(userID)).Result()
	if err != nil {
		return false, fmt.Errorf("im: presence exists: %w", err)
	}
	return n > 0, nil
}
