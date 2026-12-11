// Package ratelimit 是框架内置的令牌桶限流器，兼容 golang.org/x/time/rate 的
// 常用 NewLimiter/Allow/AllowN API。
package ratelimit

import (
	"math"
	"sync"
	"time"
)

// Limit 是每秒允许的事件数。
type Limit float64

// Inf 表示不限流。
var Inf = Limit(math.Inf(1))

// Every 返回每 interval 允许一个事件的速率。
func Every(interval time.Duration) Limit {
	if interval <= 0 {
		return Inf
	}
	return Limit(float64(time.Second) / float64(interval))
}

// Limiter 是并发安全的令牌桶。
type Limiter struct {
	mu     sync.Mutex
	limit  Limit
	burst  int
	tokens float64
	last   time.Time
}

// NewLimiter 创建令牌桶，初始令牌数为 burst。
func NewLimiter(limit Limit, burst int) *Limiter {
	if burst < 0 {
		burst = 0
	}
	return &Limiter{limit: limit, burst: burst, tokens: float64(burst), last: time.Now()}
}

// Limit 返回当前速率。
func (l *Limiter) Limit() Limit {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limit
}

// Burst 返回桶容量。
func (l *Limiter) Burst() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.burst
}

// SetLimit 调整速率。
func (l *Limiter) SetLimit(limit Limit) {
	l.mu.Lock()
	l.limit = limit
	l.mu.Unlock()
}

// SetBurst 调整桶容量；已有令牌不超过新容量。
func (l *Limiter) SetBurst(burst int) {
	if burst < 0 {
		burst = 0
	}
	l.mu.Lock()
	l.burst = burst
	if l.tokens > float64(burst) {
		l.tokens = float64(burst)
	}
	l.mu.Unlock()
}

// Allow 尝试获取一个令牌。
func (l *Limiter) Allow() bool { return l.AllowN(time.Now(), 1) }

// AllowN 尝试获取 n 个令牌。
func (l *Limiter) AllowN(now time.Time, n int) bool {
	if n <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit == Inf {
		l.last = now
		l.tokens = float64(l.burst)
		return true
	}
	l.advance(now)
	if l.tokens >= float64(n) {
		l.tokens -= float64(n)
		return true
	}
	return false
}

// Reserve 返回需要等待的时间；不阻塞。n<=0 返回 0。
func (l *Limiter) ReserveN(now time.Time, n int) time.Duration {
	if n <= 0 {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit == Inf {
		l.last = now
		l.tokens = float64(l.burst)
		return 0
	}
	l.advance(now)
	if l.tokens >= float64(n) {
		l.tokens -= float64(n)
		return 0
	}
	if l.limit <= 0 {
		return time.Duration(math.MaxInt64)
	}
	missing := float64(n) - l.tokens
	seconds := missing / float64(l.limit)
	l.tokens = 0
	return time.Duration(seconds * float64(time.Second))
}

func (l *Limiter) advance(now time.Time) {
	if l.last.IsZero() {
		l.last = now
		return
	}
	elapsed := now.Sub(l.last)
	if elapsed <= 0 {
		return
	}
	l.last = now
	if l.limit == Inf {
		l.tokens = float64(l.burst)
		return
	}
	l.tokens += elapsed.Seconds() * float64(l.limit)
	if l.tokens > float64(l.burst) {
		l.tokens = float64(l.burst)
	}
}
