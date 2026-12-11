package uploads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/redisx"
)

// RedisSessionStore 使用 Redis 保存上传会话，适合多实例共享会话元数据。
// 分片文件仍需共享临时目录（NFS/共享卷）或改用对象存储分片。
type RedisSessionStore struct {
	rdb    *redisx.Client
	prefix string
}

var _ SessionStore = (*RedisSessionStore)(nil)

// NewRedisSessionStore 创建 Redis 会话存储；prefix 默认 "uploads:session:"。
func NewRedisSessionStore(rdb *redisx.Client, prefix string) *RedisSessionStore {
	if strings.TrimSpace(prefix) == "" {
		prefix = "uploads:session:"
	}
	return &RedisSessionStore{rdb: rdb, prefix: prefix}
}

// Create 使用 SET NX 保存新会话，并设置到 ExpiresAt 的 TTL。
func (s *RedisSessionStore) Create(ctx context.Context, session Session) error {
	if s == nil || s.rdb == nil {
		return errors.New("uploads: redis client required")
	}
	ttl := time.Until(session.ExpiresAt)
	if ttl <= 0 {
		return fmt.Errorf("%w: session already expired", ErrInvalidRequest)
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("uploads: marshal session: %w", err)
	}
	ok, err := s.rdb.SetNX(ctx, s.key(session.ID), data, ttl).Result()
	if err != nil {
		return fmt.Errorf("uploads: save session: %w", err)
	}
	if !ok {
		return fmt.Errorf("%w: session already exists", ErrInvalidRequest)
	}
	return nil
}

// Get 读取会话。
func (s *RedisSessionStore) Get(ctx context.Context, id string) (Session, bool, error) {
	if s == nil || s.rdb == nil {
		return Session{}, false, errors.New("uploads: redis client required")
	}
	data, err := s.rdb.Get(ctx, s.key(id)).Bytes()
	if errors.Is(err, redisx.Nil) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return Session{}, false, fmt.Errorf("uploads: decode session: %w", err)
	}
	if session.Received == nil {
		session.Received = map[int]int64{}
	}
	return session, true, nil
}

// Update 覆盖会话并刷新 TTL。
func (s *RedisSessionStore) Update(ctx context.Context, session Session) error {
	if s == nil || s.rdb == nil {
		return errors.New("uploads: redis client required")
	}
	ttl := time.Until(session.ExpiresAt)
	if ttl <= 0 {
		return fmt.Errorf("%w: session already expired", ErrInvalidRequest)
	}
	data, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("uploads: marshal session: %w", err)
	}
	if err := s.rdb.Set(ctx, s.key(session.ID), data, ttl).Err(); err != nil {
		return fmt.Errorf("uploads: update session: %w", err)
	}
	return nil
}

// Delete 删除会话。
func (s *RedisSessionStore) Delete(ctx context.Context, id string) error {
	if s == nil || s.rdb == nil {
		return errors.New("uploads: redis client required")
	}
	return s.rdb.Del(ctx, s.key(id)).Err()
}

// List 使用 SCAN 返回全部会话，供清理任务使用。
func (s *RedisSessionStore) List(ctx context.Context) ([]Session, error) {
	if s == nil || s.rdb == nil {
		return nil, errors.New("uploads: redis client required")
	}
	var sessions []Session
	var cursor uint64
	for {
		keys, next, err := s.rdb.Scan(ctx, cursor, s.prefix+"*", 100).Result()
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			data, err := s.rdb.Get(ctx, key).Bytes()
			if errors.Is(err, redisx.Nil) {
				continue
			}
			if err != nil {
				return nil, err
			}
			var session Session
			if err := json.Unmarshal(data, &session); err != nil {
				return nil, fmt.Errorf("uploads: decode session: %w", err)
			}
			if session.Received == nil {
				session.Received = map[int]int64{}
			}
			sessions = append(sessions, session)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return sessions, nil
}

func (s *RedisSessionStore) key(id string) string { return s.prefix + id }
