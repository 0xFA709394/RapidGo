package oauth2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// StateStore 保存授权流程的 state、PKCE verifier 与返回地址。
// Take 必须是原子的「读取并删除」，保证同一 state 只能回调一次。
type StateStore interface {
	Save(ctx context.Context, state State) error
	Take(ctx context.Context, id string) (State, bool, error)
}

// MemoryStateStore 是进程内 state 存储，适合单实例部署与测试。
type MemoryStateStore struct {
	mu      sync.Mutex
	entries map[string]State
	max     int
}

// NewMemoryStateStore 创建内存 state 存储；maxEntries<=0 使用默认 10000。
func NewMemoryStateStore(maxEntries int) *MemoryStateStore {
	if maxEntries <= 0 {
		maxEntries = 10000
	}
	return &MemoryStateStore{entries: map[string]State{}, max: maxEntries}
}

// Save 保存 state。
func (s *MemoryStateStore) Save(ctx context.Context, state State) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(state.ID) == "" {
		return fmt.Errorf("oauth2: state id required")
	}
	if !time.Now().Before(state.ExpiresAt) {
		return fmt.Errorf("oauth2: state already expired")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.max {
		now := time.Now()
		for k, v := range s.entries {
			if !now.Before(v.ExpiresAt) {
				delete(s.entries, k)
			}
		}
		if len(s.entries) >= s.max {
			for k := range s.entries {
				delete(s.entries, k)
				break
			}
		}
	}
	s.entries[state.ID] = state
	return nil
}

// Take 原子取出并删除 state；不存在或过期返回 ok=false。
func (s *MemoryStateStore) Take(ctx context.Context, id string) (State, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return State{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.entries[id]
	if !ok {
		return State{}, false, nil
	}
	delete(s.entries, id)
	if !time.Now().Before(state.ExpiresAt) {
		return State{}, false, nil
	}
	return state, true, nil
}

// Len 返回当前保存数量（含未清理的过期项）。
func (s *MemoryStateStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// RedisStateStore 使用 Redis 保存 state，适合多实例部署。
// Take 使用 GETDEL（Redis 6.2+）保证原子一次性消费。
type RedisStateStore struct {
	rdb    redis.UniversalClient
	prefix string
}

// NewRedisStateStore 创建 Redis state 存储；prefix 为空时使用 "oauth2:state:"。
func NewRedisStateStore(rdb redis.UniversalClient, prefix string) *RedisStateStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "oauth2:state:"
	}
	return &RedisStateStore{rdb: rdb, prefix: prefix}
}

// Save 序列化 state 并写入 Redis。
func (s *RedisStateStore) Save(ctx context.Context, state State) error {
	if s == nil || s.rdb == nil {
		return errors.New("oauth2: redis client required")
	}
	if strings.TrimSpace(state.ID) == "" {
		return fmt.Errorf("oauth2: state id required")
	}
	ttl := time.Until(state.ExpiresAt)
	if ttl <= 0 {
		return fmt.Errorf("oauth2: state already expired")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("oauth2: marshal state: %w", err)
	}
	return s.rdb.Set(ctx, s.key(state.ID), data, ttl).Err()
}

// Take 原子读取并删除 state。
func (s *RedisStateStore) Take(ctx context.Context, id string) (State, bool, error) {
	if s == nil || s.rdb == nil {
		return State{}, false, errors.New("oauth2: redis client required")
	}
	data, err := s.rdb.GetDel(ctx, s.key(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, false, fmt.Errorf("oauth2: decode state: %w", err)
	}
	if !time.Now().Before(state.ExpiresAt) {
		return State{}, false, nil
	}
	return state, true, nil
}

func (s *RedisStateStore) key(id string) string { return s.prefix + id }

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
