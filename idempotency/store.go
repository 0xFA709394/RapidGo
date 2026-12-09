// Package idempotency 提供 HTTP 幂等请求的并发领取、响应存储与重放能力。
package idempotency

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ErrConflict 表示同一幂等键被用于不同请求内容。
var ErrConflict = errors.New("idempotency: key reused with different payload")

// Response 是可重放的 HTTP 响应。
type Response struct {
	Status int         `json:"status"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body"`
}

// Store 保存请求领取状态和最终响应。实现必须保证 Claim、Complete、Release 的令牌检查原子性。
type Store interface {
	Claim(ctx context.Context, key, token, fingerprint string, lockTTL time.Duration) (bool, error)
	Load(ctx context.Context, key string) (Response, bool, error)
	Complete(ctx context.Context, key, token string, response Response, ttl time.Duration) (bool, error)
	Release(ctx context.Context, key, token string) error
}
