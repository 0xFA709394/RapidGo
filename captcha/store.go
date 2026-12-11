package captcha

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Store 保存验证码答案。Take 必须是原子的「读取并删除」，
// 保证同一挑战在并发校验下只会成功一次。
type Store interface {
	Set(ctx context.Context, id, answer string, ttl time.Duration) error
	Take(ctx context.Context, id string) (answer string, ok bool, err error)
}

type memoryEntry struct {
	answer    string
	expiresAt time.Time
}

// MemoryStore 进程内验证码存储，适合单实例部署与测试。
// 多实例部署请使用 RedisStore，保证任意节点都能校验。
type MemoryStore struct {
	mu      sync.Mutex
	entries map[string]memoryEntry
	max     int
}

// NewMemoryStore 创建内存存储；maxEntries<=0 使用默认 50000。
// 容量达到上限时先清理过期项，仍满则淘汰一个随机项，保证验证码端点不被旧数据拖垮。
func NewMemoryStore(maxEntries int) *MemoryStore {
	if maxEntries <= 0 {
		maxEntries = 50000
	}
	return &MemoryStore{entries: map[string]memoryEntry{}, max: maxEntries}
}

// Set 保存答案。
func (s *MemoryStore) Set(ctx context.Context, id, answer string, ttl time.Duration) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(id) == "" || strings.TrimSpace(answer) == "" {
		return fmt.Errorf("captcha: id and answer required")
	}
	if ttl <= 0 {
		return fmt.Errorf("captcha: ttl must be positive")
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.max {
		s.purgeExpiredLocked(now)
		if len(s.entries) >= s.max {
			for k := range s.entries {
				delete(s.entries, k)
				break
			}
		}
	}
	s.entries[id] = memoryEntry{answer: answer, expiresAt: now.Add(ttl)}
	return nil
}

// Take 原子读取并删除答案；不存在或已过期返回 ok=false。
func (s *MemoryStore) Take(ctx context.Context, id string) (string, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[id]
	if !ok {
		return "", false, nil
	}
	delete(s.entries, id)
	if !time.Now().Before(entry.expiresAt) {
		return "", false, nil
	}
	return entry.answer, true, nil
}

// Len 返回当前保存的挑战数量（含尚未清理的过期项），用于监控与测试。
func (s *MemoryStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *MemoryStore) purgeExpiredLocked(now time.Time) {
	for k, v := range s.entries {
		if !now.Before(v.expiresAt) {
			delete(s.entries, k)
		}
	}
}

// RedisStore 基于 Redis 的验证码存储，适用于多实例部署。
// Take 使用 GETDEL（Redis 6.2+）保证读取与删除的原子性。
type RedisStore struct {
	rdb    redis.UniversalClient
	prefix string
}

// NewRedisStore 创建 Redis 存储。prefix 为空时使用 "captcha:"；
// 传入的 prefix 会原样拼在挑战 ID 前。
func NewRedisStore(rdb redis.UniversalClient, prefix string) *RedisStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "captcha:"
	}
	return &RedisStore{rdb: rdb, prefix: prefix}
}

// Set 保存答案并设置 TTL。
func (s *RedisStore) Set(ctx context.Context, id, answer string, ttl time.Duration) error {
	if s == nil || s.rdb == nil {
		return errors.New("captcha: redis client required")
	}
	if strings.TrimSpace(id) == "" || strings.TrimSpace(answer) == "" {
		return fmt.Errorf("captcha: id and answer required")
	}
	if ttl <= 0 {
		return fmt.Errorf("captcha: ttl must be positive")
	}
	return s.rdb.Set(ctx, s.key(id), answer, ttl).Err()
}

// Take 原子读取并删除答案；不存在返回 ok=false。
func (s *RedisStore) Take(ctx context.Context, id string) (string, bool, error) {
	if s == nil || s.rdb == nil {
		return "", false, errors.New("captcha: redis client required")
	}
	value, err := s.rdb.GetDel(ctx, s.key(id)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (s *RedisStore) key(id string) string { return s.prefix + id }
