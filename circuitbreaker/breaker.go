// Package circuitbreaker 提供线程安全的三态熔断器，用于隔离持续故障的下游依赖。
package circuitbreaker

import (
	"errors"
	"sync"
	"time"
)

// ErrOpen 表示熔断器处于打开状态或半开探测名额已满。
var ErrOpen = errors.New("circuitbreaker: open")

// State 是熔断器状态。
type State string

const (
	Closed   State = "closed"
	Open     State = "open"
	HalfOpen State = "half_open"
)

// Options 控制熔断阈值和恢复策略。零值使用默认值。
type Options struct {
	FailureThreshold int
	SuccessThreshold int
	OpenTimeout      time.Duration
	HalfOpenMax      int
}

// Permit 是一次已放行调用的凭证，只能在结束时 Record 一次。
type Permit struct {
	breaker    *Breaker
	generation uint64
	halfOpen   bool
	once       sync.Once
}

// Breaker 统计连续结果，在持续故障时快速拒绝调用，并定时允许少量恢复探测。
type Breaker struct {
	failureThreshold int
	successThreshold int
	openTimeout      time.Duration
	halfOpenMax      int
	now              func() time.Time

	mu         sync.Mutex
	state      State
	generation uint64
	openedAt   time.Time
	failures   int
	successes  int
	inFlight   int
}

// New 创建熔断器。默认连续 5 次失败打开、打开 30s、2 次连续成功恢复、半开最多 1 个并发探测。
func New(opts Options) (*Breaker, error) {
	if opts.FailureThreshold < 0 || opts.SuccessThreshold < 0 || opts.OpenTimeout < 0 || opts.HalfOpenMax < 0 {
		return nil, errors.New("circuitbreaker: options must not be negative")
	}
	if opts.FailureThreshold == 0 {
		opts.FailureThreshold = 5
	}
	if opts.SuccessThreshold == 0 {
		opts.SuccessThreshold = 2
	}
	if opts.OpenTimeout == 0 {
		opts.OpenTimeout = 30 * time.Second
	}
	if opts.HalfOpenMax == 0 {
		opts.HalfOpenMax = 1
	}
	return &Breaker{
		failureThreshold: opts.FailureThreshold,
		successThreshold: opts.SuccessThreshold,
		openTimeout:      opts.OpenTimeout,
		halfOpenMax:      opts.HalfOpenMax,
		now:              time.Now,
		state:            Closed,
	}, nil
}

// Acquire 申请一次调用。半开状态下会占用一个探测名额，调用结束后必须记录结果。
func (b *Breaker) Acquire() (*Permit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Open {
		if b.now().Sub(b.openedAt) < b.openTimeout {
			return nil, ErrOpen
		}
		b.state = HalfOpen
		b.generation++
		b.successes = 0
		b.inFlight = 0
	}
	permit := &Permit{breaker: b, generation: b.generation, halfOpen: b.state == HalfOpen}
	if b.state == HalfOpen {
		if b.inFlight >= b.halfOpenMax {
			return nil, ErrOpen
		}
		b.inFlight++
	}
	return permit, nil
}

// Record 记录调用结果。状态迁移前签发的过期凭证会被忽略，重复记录无效。
func (p *Permit) Record(success bool) {
	p.finish(success, true)
}

// Discard 释放调用凭证但不计入成功或失败，适用于调用方主动取消。
func (p *Permit) Discard() {
	p.finish(false, false)
}

func (p *Permit) finish(success, counted bool) {
	p.once.Do(func() {
		b := p.breaker
		b.mu.Lock()
		defer b.mu.Unlock()
		if p.generation != b.generation {
			return
		}
		switch b.state {
		case Closed:
			if !counted {
				return
			}
			if success {
				b.failures = 0
				return
			}
			b.failures++
			if b.failures >= b.failureThreshold {
				b.openLocked(b.now())
			}
		case HalfOpen:
			if !p.halfOpen {
				return
			}
			if b.inFlight > 0 {
				b.inFlight--
			}
			if !counted {
				return
			}
			if !success {
				b.openLocked(b.now())
				return
			}
			b.successes++
			if b.successes >= b.successThreshold {
				b.state = Closed
				b.generation++
				b.failures = 0
				b.successes = 0
				b.inFlight = 0
			}
		}
	})
}

// State 返回当前状态；Open 到期后会在下次 Acquire 时转为 HalfOpen。
func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

func (b *Breaker) openLocked(now time.Time) {
	b.state = Open
	b.generation++
	b.openedAt = now
	b.failures = 0
	b.successes = 0
	b.inFlight = 0
}
