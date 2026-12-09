package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type redisEntry struct {
	Token       string    `json:"token"`
	Fingerprint string    `json:"fingerprint"`
	Response    *Response `json:"response,omitempty"`
}

// RedisStore 使用 Redis 原子操作和 Lua 脚本实现跨实例幂等存储。
type RedisStore struct {
	client redis.UniversalClient
}

// NewRedisStore 创建 Redis 幂等存储，可直接传入 cache.Client.Raw()。
func NewRedisStore(client redis.UniversalClient) (*RedisStore, error) {
	if client == nil {
		return nil, errors.New("idempotency: nil redis client")
	}
	return &RedisStore{client: client}, nil
}

// Claim 使用 SET NX 原子领取幂等键。
func (s *RedisStore) Claim(ctx context.Context, key, token, fingerprint string, lockTTL time.Duration) (bool, error) {
	data, err := json.Marshal(redisEntry{Token: token, Fingerprint: fingerprint})
	if err != nil {
		return false, err
	}
	for {
		claimed, err := s.client.SetNX(ctx, key, data, lockTTL).Result()
		if err != nil {
			return false, fmt.Errorf("idempotency: redis claim: %w", err)
		}
		if claimed {
			return true, nil
		}
		raw, err := s.client.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("idempotency: redis read claim: %w", err)
		}
		var entry redisEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return false, fmt.Errorf("idempotency: redis decode claim: %w", err)
		}
		if entry.Fingerprint != fingerprint {
			return false, ErrConflict
		}
		return false, nil
	}
}

// Load 读取已完成响应。
func (s *RedisStore) Load(ctx context.Context, key string) (Response, bool, error) {
	raw, err := s.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return Response{}, false, nil
	}
	if err != nil {
		return Response{}, false, fmt.Errorf("idempotency: redis load: %w", err)
	}
	var entry redisEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Response{}, false, fmt.Errorf("idempotency: redis decode response: %w", err)
	}
	if entry.Response == nil {
		return Response{}, false, nil
	}
	return *entry.Response, true, nil
}

var completeScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local entry = cjson.decode(raw)
if entry.token ~= ARGV[1] then return 0 end
entry.response = cjson.decode(ARGV[2])
redis.call('SET', KEYS[1], cjson.encode(entry), 'PX', ARGV[3])
return 1
`)

// Complete 通过 Lua 校验令牌后保存响应，避免过期请求覆盖新请求。
func (s *RedisStore) Complete(ctx context.Context, key, token string, response Response, ttl time.Duration) (bool, error) {
	data, err := json.Marshal(response)
	if err != nil {
		return false, fmt.Errorf("idempotency: encode response: %w", err)
	}
	result, err := completeScript.Run(ctx, s.client, []string{key}, token, data, durationMilliseconds(ttl)).Int()
	if err != nil {
		return false, fmt.Errorf("idempotency: redis complete: %w", err)
	}
	return result == 1, nil
}

var releaseScript = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if not raw then return 0 end
local entry = cjson.decode(raw)
if entry.token ~= ARGV[1] or entry.response then return 0 end
return redis.call('DEL', KEYS[1])
`)

// Release 通过 Lua 校验令牌后释放处理中锁。
func (s *RedisStore) Release(ctx context.Context, key, token string) error {
	if err := releaseScript.Run(ctx, s.client, []string{key}, token).Err(); err != nil {
		return fmt.Errorf("idempotency: redis release: %w", err)
	}
	return nil
}

func durationMilliseconds(d time.Duration) int64 {
	ms := d.Milliseconds()
	if ms < 1 {
		return 1
	}
	return ms
}
