package idempotency

import (
	"context"
	"net/http"
	"sync"
	"time"
)

type memoryEntry struct {
	token       string
	fingerprint string
	response    *Response
	expiresAt   time.Time
}

// MemoryStore 是单进程幂等存储，适合开发和单实例服务。多实例部署应使用 RedisStore。
type MemoryStore struct {
	mu          sync.Mutex
	entries     map[string]memoryEntry
	lastCleanup time.Time
}

// NewMemoryStore 创建进程内幂等存储。
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{entries: map[string]memoryEntry{}}
}

// Claim 原子领取幂等键；已存在且请求指纹不同返回 ErrConflict。
func (s *MemoryStore) Claim(ctx context.Context, key, token, fingerprint string, lockTTL time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup(now)
	if e, ok := s.entries[key]; ok && now.Before(e.expiresAt) {
		if e.fingerprint != fingerprint {
			return false, ErrConflict
		}
		return false, nil
	}
	s.entries[key] = memoryEntry{token: token, fingerprint: fingerprint, expiresAt: now.Add(lockTTL)}
	return true, nil
}

// Load 读取已完成响应；不存在、已过期或仍在处理中时 ok=false。
func (s *MemoryStore) Load(ctx context.Context, key string) (Response, bool, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, false, err
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok || !now.Before(e.expiresAt) || e.response == nil {
		return Response{}, false, nil
	}
	return cloneResponse(*e.response), true, nil
}

// Complete 仅允许当前令牌持有者保存响应并设置结果保留时间。
func (s *MemoryStore) Complete(ctx context.Context, key, token string, response Response, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[key]
	if !ok || e.token != token || e.response != nil || !time.Now().Before(e.expiresAt) {
		return false, nil
	}
	response = cloneResponse(response)
	s.entries[key] = memoryEntry{
		token:       token,
		fingerprint: e.fingerprint,
		response:    &response,
		expiresAt:   time.Now().Add(ttl),
	}
	return true, nil
}

// Release 释放当前令牌持有的处理中锁，不删除已完成响应。
func (s *MemoryStore) Release(ctx context.Context, key, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[key]; ok && e.token == token && e.response == nil {
		delete(s.entries, key)
	}
	return nil
}

func (s *MemoryStore) cleanup(now time.Time) {
	if now.Sub(s.lastCleanup) < time.Minute {
		return
	}
	for key, e := range s.entries {
		if !now.Before(e.expiresAt) {
			delete(s.entries, key)
		}
	}
	s.lastCleanup = now
}

func cloneResponse(src Response) Response {
	dst := Response{Status: src.Status, Header: make(http.Header, len(src.Header)), Body: append([]byte(nil), src.Body...)}
	for key, values := range src.Header {
		dst.Header[key] = append([]string(nil), values...)
	}
	return dst
}
