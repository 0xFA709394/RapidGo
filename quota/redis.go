package quota

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const takeScript = `
local used = tonumber(redis.call('GET', KEYS[1]) or '0')
local limit = tonumber(ARGV[1])
local cost = tonumber(ARGV[2])
local ttl = tonumber(ARGV[3])
if used + cost > limit then
  return {0, used}
end
local value = redis.call('INCRBY', KEYS[1], cost)
if value == cost then
  redis.call('PEXPIRE', KEYS[1], ttl)
end
return {1, value}
`

// RedisStore 使用 Lua 原子扣减 Redis 配额，多实例共享。
type RedisStore struct {
	rdb redis.UniversalClient
}

// NewRedisStore 创建 Redis 配额存储。
func NewRedisStore(rdb redis.UniversalClient) (*RedisStore, error) {
	if rdb == nil {
		return nil, errors.New("quota: redis client required")
	}
	return &RedisStore{rdb: rdb}, nil
}

// Take 调用 Lua 脚本原子检查并扣减。
func (s *RedisStore) Take(ctx context.Context, key string, limit, cost int64, ttl time.Duration) (TakeResult, error) {
	if s == nil || s.rdb == nil {
		return TakeResult{}, errors.New("quota: redis store required")
	}
	if ttl <= 0 {
		return TakeResult{}, errors.New("quota: ttl must be positive")
	}
	result, err := s.rdb.Eval(ctx, takeScript, []string{key}, limit, cost, ttl.Milliseconds()).Slice()
	if err != nil {
		return TakeResult{}, err
	}
	if len(result) != 2 {
		return TakeResult{}, errors.New("quota: unexpected redis script result")
	}
	allowed, _ := result[0].(int64)
	used, _ := result[1].(int64)
	return TakeResult{Allowed: allowed == 1, Used: used}, nil
}

// Reset 删除 key。
func (s *RedisStore) Reset(ctx context.Context, key string) error {
	if s == nil || s.rdb == nil {
		return errors.New("quota: redis store required")
	}
	return s.rdb.Del(ctx, key).Err()
}
