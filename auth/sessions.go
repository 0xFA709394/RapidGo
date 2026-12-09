package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// SessionInfo 是用户一个有效 Access 会话。
type SessionInfo struct {
	JTI       string
	ExpiresAt time.Time
}

// SessionRegistry 按用户记录会话并支持一键全部撤销。
type SessionRegistry struct {
	client        redis.UniversalClient
	revoker       TokenRevoker
	refreshStore  RefreshStore
	prefix        string
	refreshPrefix string
}

// NewSessionRegistry 创建会话注册表，默认前缀 rapidgo:user-sessions:。
func NewSessionRegistry(client redis.UniversalClient, revoker TokenRevoker, prefix string) (*SessionRegistry, error) {
	if client == nil {
		return nil, errors.New("auth: nil session registry client")
	}
	if revoker == nil {
		return nil, errors.New("auth: session token revoker required")
	}
	if prefix == "" {
		prefix = "rapidgo:user-sessions:"
	}
	return &SessionRegistry{client: client, revoker: revoker, prefix: prefix}, nil
}

// WithRefreshStore 启用 Refresh Token 会话登记和 RevokeAll 一并撤销。
func (r *SessionRegistry) WithRefreshStore(store RefreshStore) *SessionRegistry {
	r.refreshStore = store
	r.refreshPrefix = "rapidgo:refresh-sessions:"
	return r
}

// Register 登记一个 JTI 及有效期，同时清理该用户已过期会话。
func (r *SessionRegistry) Register(ctx context.Context, userID, jti string, ttl time.Duration) error {
	if userID == "" || jti == "" {
		return errors.New("auth: user ID and JTI required")
	}
	if ttl <= 0 {
		return errors.New("auth: session TTL must be positive")
	}
	key := r.key(userID)
	expires := time.Now().Add(ttl).Unix()
	if err := r.client.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(time.Now().Unix(), 10)).Err(); err != nil {
		return fmt.Errorf("auth: clean expired sessions: %w", err)
	}
	if err := r.client.ZAdd(ctx, key, redis.Z{Score: float64(expires), Member: jti}).Err(); err != nil {
		return fmt.Errorf("auth: register session: %w", err)
	}
	return nil
}

// RegisterRefresh 登记 refresh token 摘要和主体，供 RevokeAll 一并撤销。
func (r *SessionRegistry) RegisterRefresh(ctx context.Context, userID, refreshToken string, principal Principal, ttl time.Duration) error {
	if r.refreshStore == nil {
		return errors.New("auth: refresh store not configured")
	}
	if userID == "" || refreshToken == "" {
		return errors.New("auth: user ID and refresh token required")
	}
	if ttl <= 0 {
		return errors.New("auth: session TTL must be positive")
	}
	hash := HashToken(refreshToken)
	if err := r.refreshStore.Save(ctx, hash, principal, ttl); err != nil {
		return err
	}
	registered := false
	defer func() {
		if !registered {
			_ = r.refreshStore.Revoke(context.Background(), hash)
		}
	}()
	key := r.refreshPrefix + r.key(userID)
	expires := time.Now().Add(ttl).Unix()
	if err := r.client.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(time.Now().Unix(), 10)).Err(); err != nil {
		return fmt.Errorf("auth: clean expired refresh sessions: %w", err)
	}
	if err := r.client.ZAdd(ctx, key, redis.Z{Score: float64(expires), Member: hash}).Err(); err != nil {
		return fmt.Errorf("auth: register refresh session: %w", err)
	}
	registered = true
	return nil
}

// Sessions 返回用户未过期会话，按过期时间升序。
func (r *SessionRegistry) Sessions(ctx context.Context, userID string) ([]SessionInfo, error) {
	if userID == "" {
		return nil, errors.New("auth: user ID required")
	}
	key := r.key(userID)
	now := time.Now()
	if err := r.client.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(now.Unix(), 10)).Err(); err != nil {
		return nil, fmt.Errorf("auth: clean expired sessions: %w", err)
	}
	items, err := r.client.ZRangeByScoreWithScores(ctx, key, &redis.ZRangeBy{
		Min: strconv.FormatInt(now.Unix(), 10), Max: "+inf",
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("auth: list sessions: %w", err)
	}
	sessions := make([]SessionInfo, 0, len(items))
	for _, item := range items {
		sessions = append(sessions, SessionInfo{JTI: item.Member.(string), ExpiresAt: time.Unix(int64(item.Score), 0)})
	}
	return sessions, nil
}

// Remove 移除并撤销单个会话，重复执行返回 nil。
func (r *SessionRegistry) Remove(ctx context.Context, userID, jti string, ttl time.Duration) error {
	if userID == "" || jti == "" {
		return errors.New("auth: user ID and JTI required")
	}
	if ttl <= 0 {
		return errors.New("auth: session TTL must be positive")
	}
	if err := r.revoker.Revoke(ctx, jti, ttl); err != nil {
		return err
	}
	if err := r.client.ZRem(ctx, r.key(userID), jti).Err(); err != nil {
		return fmt.Errorf("auth: remove session: %w", err)
	}
	return nil
}

// RevokeAll 通过 WATCH 事务撤销用户全部当前会话，新会话可在完成后重新登录。
func (r *SessionRegistry) RevokeAll(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("auth: user ID required")
	}
	key := r.key(userID)
	refreshKey := r.refreshPrefix + r.key(userID)
	for attempt := 0; attempt < 5; attempt++ {
		err := r.client.Watch(ctx, func(tx *redis.Tx) error {
			now := time.Now()
			items, err := tx.ZRangeByScoreWithScores(ctx, key, &redis.ZRangeBy{
				Min: strconv.FormatInt(now.Unix(), 10), Max: "+inf",
			}).Result()
			if err != nil {
				return err
			}
			_, err = tx.Pipelined(ctx, func(pipe redis.Pipeliner) error {
				for _, item := range items {
					jti := item.Member.(string)
					ttl := time.Duration(int64(item.Score)-now.Unix()) * time.Second
					if ttl > 0 {
						if err := r.revoker.Revoke(ctx, jti, ttl); err != nil {
							return err
						}
					}
				}
				pipe.Del(ctx, key)
				if r.refreshStore != nil {
					refreshItems, err := tx.ZRangeByScoreWithScores(ctx, refreshKey, &redis.ZRangeBy{
						Min: strconv.FormatInt(now.Unix(), 10), Max: "+inf",
					}).Result()
					if err != nil {
						return err
					}
					for _, item := range refreshItems {
						if err := r.refreshStore.Revoke(ctx, item.Member.(string)); err != nil {
							return err
						}
					}
					pipe.Del(ctx, refreshKey)
				}
				return nil
			})
			return err
		}, key, refreshKey)
		if err == nil {
			return nil
		}
		if !errors.Is(err, redis.TxFailedErr) {
			return fmt.Errorf("auth: revoke all sessions: %w", err)
		}
	}
	return errors.New("auth: revoke all sessions conflict after retries")
}

func (r *SessionRegistry) key(userID string) string {
	digest := sha256.Sum256([]byte(userID))
	return r.prefix + hex.EncodeToString(digest[:])
}
