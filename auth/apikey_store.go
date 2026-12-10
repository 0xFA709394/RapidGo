package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// StaticAPIKeyStore 是并发安全的进程内服务凭据存储，支持运行时添加、替换和撤销。
// 多实例部署应使用共享数据库/Redis，或在每个实例同步执行相同轮换操作。
type StaticAPIKeyStore struct {
	mu      sync.RWMutex
	entries map[string]StaticAPIKey
}

// NewStaticAPIKeyStore 创建可轮换存储。允许空初始集合，之后通过 Put 添加凭据。
func NewStaticAPIKeyStore(keys map[string]StaticAPIKey) (*StaticAPIKeyStore, error) {
	s := &StaticAPIKeyStore{entries: map[string]StaticAPIKey{}}
	for key, entry := range keys {
		if err := s.Put(key, entry); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Put 添加或替换一把 API Key。完整密钥只转换为摘要，不会保存在存储中。
func (s *StaticAPIKeyStore) Put(key string, entry StaticAPIKey) error {
	if key == "" {
		return errors.New("auth: empty API key")
	}
	if strings.TrimSpace(entry.Principal.UserID) == "" {
		return errors.New("auth: API key principal user ID required")
	}
	entry.Principal = clonePrincipal(entry.Principal)
	hash := HashToken(key)
	s.mu.Lock()
	s.entries[hash] = entry
	s.mu.Unlock()
	return nil
}

// Revoke 立即撤销 API Key；未知或空密钥视为已撤销，可安全重复调用。
func (s *StaticAPIKeyStore) Revoke(key string) {
	hash := HashToken(key)
	s.mu.Lock()
	delete(s.entries, hash)
	s.mu.Unlock()
}

// Authenticate 校验 API Key，并检查其最新过期时间。
func (s *StaticAPIKeyStore) Authenticate(ctx context.Context, key string) (Principal, error) {
	if err := ctx.Err(); err != nil {
		return Principal{}, err
	}
	hash := HashToken(key)
	s.mu.RLock()
	entry, ok := s.entries[hash]
	s.mu.RUnlock()
	if key == "" || !ok || !entry.ExpiresAt.IsZero() && !time.Now().Before(entry.ExpiresAt) {
		return Principal{}, ErrInvalidAPIKey
	}
	return clonePrincipal(entry.Principal), nil
}

// Authenticator 返回可直接装配 HTTP/gRPC 中间件的认证函数。
func (s *StaticAPIKeyStore) Authenticator() APIKeyAuthenticator {
	return s.Authenticate
}
