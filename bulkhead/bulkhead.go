// Package bulkhead 提供有界并发和等待队列，隔离依赖或接口的资源消耗。
package bulkhead

import (
	"context"
	"errors"
	"sync"
)

// ErrFull 表示并发名额及等待队列均已满。
var ErrFull = errors.New("bulkhead: full")

// Limiter 限制同时执行的任务数，并允许有限数量的调用方等待。
type Limiter struct {
	tokens   chan struct{}
	maxQueue int
	mu       sync.Mutex
	waiting  int
}

// New 创建并发限制器。maxConcurrent 必须大于零，maxQueue=0 表示无名额时立即失败。
func New(maxConcurrent, maxQueue int) (*Limiter, error) {
	if maxConcurrent <= 0 {
		return nil, errors.New("bulkhead: maxConcurrent must be positive")
	}
	if maxQueue < 0 {
		return nil, errors.New("bulkhead: maxQueue must not be negative")
	}
	return &Limiter{tokens: make(chan struct{}, maxConcurrent), maxQueue: maxQueue}, nil
}

// Acquire 获取执行名额。返回的 release 可安全重复调用，调用方必须执行 release。
func (l *Limiter) Acquire(ctx context.Context) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case l.tokens <- struct{}{}:
		return newRelease(l.tokens), nil
	default:
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.waiting >= l.maxQueue {
		l.mu.Unlock()
		return nil, ErrFull
	}
	l.waiting++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.waiting--
		l.mu.Unlock()
	}()
	select {
	case l.tokens <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-l.tokens
			return nil, err
		}
		return newRelease(l.tokens), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Do 在并发名额内执行 fn，并在返回或 panic 时自动释放名额。
func (l *Limiter) Do(ctx context.Context, fn func(context.Context) error) error {
	release, err := l.Acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn(ctx)
}

func newRelease(tokens chan struct{}) func() {
	var once sync.Once
	return func() {
		once.Do(func() { <-tokens })
	}
}
