// Package securityevents 提供安全事件的异步批量写入 Sink，
// 避免 SecurityEvents 中间件在安全拒绝路径上阻塞数据库/消息队列。
package securityevents

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

// Store 批量持久化安全事件。实现应自行处理超时/幂等，Sink 会做有限重试。
type Store interface {
	Write(ctx context.Context, events []middleware.SecurityEvent) error
}

// Options 配置异步 Sink。零值使用默认值。
type Options struct {
	QueueSize     int
	BatchSize     int
	FlushInterval time.Duration
	WriteTimeout  time.Duration
	MaxRetries    int
	RetryBackoff  time.Duration
	Logger        *slog.Logger
}

// Sink 是非阻塞安全事件写入器。
type Sink struct {
	store   Store
	log     *slog.Logger
	queue   chan middleware.SecurityEvent
	batch   int
	flush   time.Duration
	timeout time.Duration
	retries int
	backoff time.Duration

	dropped atomic.Uint64
	closed  atomic.Bool

	mu      sync.Mutex
	started bool
	stop    chan struct{}
	done    chan struct{}
}

// NewSink 创建异步安全事件 Sink。
func NewSink(store Store, opts Options) (*Sink, error) {
	if store == nil {
		return nil, errors.New("securityevents: store required")
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 4096
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 50
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = time.Second
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = 5 * time.Second
	}
	if opts.MaxRetries < 0 {
		return nil, errors.New("securityevents: max retries must not be negative")
	}
	if opts.RetryBackoff <= 0 {
		opts.RetryBackoff = 200 * time.Millisecond
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Sink{
		store: store, log: opts.Logger,
		queue: make(chan middleware.SecurityEvent, opts.QueueSize),
		batch: opts.BatchSize, flush: opts.FlushInterval, timeout: opts.WriteTimeout,
		retries: opts.MaxRetries, backoff: opts.RetryBackoff,
	}, nil
}

// Name 组件名。
func (s *Sink) Name() string { return "security-events-sink" }

// Handler 返回 middleware.SecurityEventSink；队列满时丢弃并计数，不阻塞请求。
func (s *Sink) Handler() middleware.SecurityEventSink {
	return func(_ context.Context, event middleware.SecurityEvent) {
		if s == nil || s.closed.Load() {
			return
		}
		select {
		case s.queue <- event:
		default:
			s.dropped.Add(1)
		}
	}
}

// Dropped 返回队列满时丢弃的事件数。
func (s *Sink) Dropped() uint64 { return s.dropped.Load() }

// Start 启动后台批量写入。
func (s *Sink) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return errors.New("securityevents: sink already started")
	}
	s.closed.Store(false)
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	s.started = true
	go s.loop(s.stop, s.done)
	return nil
}

// Stop 停止接收新事件、排空队列并等待写入；ctx 到期返回错误。
func (s *Sink) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return nil
	}
	s.closed.Store(true)
	stop, done := s.stop, s.done
	s.started = false
	s.mu.Unlock()
	close(stop)
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Sink) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.flush)
	defer ticker.Stop()
	batch := make([]middleware.SecurityEvent, 0, s.batch)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		events := append([]middleware.SecurityEvent(nil), batch...)
		s.writeBatch(events)
		batch = batch[:0]
	}
	for {
		select {
		case event := <-s.queue:
			batch = append(batch, event)
			if len(batch) >= s.batch {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-stop:
			for {
				select {
				case event := <-s.queue:
					batch = append(batch, event)
					if len(batch) >= s.batch {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *Sink) writeBatch(events []middleware.SecurityEvent) {
	var err error
	for attempt := 0; attempt <= s.retries; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
		err = s.store.Write(ctx, events)
		cancel()
		if err == nil {
			return
		}
		if attempt < s.retries {
			timer := time.NewTimer(s.backoff)
			select {
			case <-timer.C:
			case <-s.stop:
				timer.Stop()
				s.log.Error("security event write failed during shutdown", "err", err, "count", len(events))
				return
			}
		}
	}
	s.log.Error("security event write failed, events dropped", "err", err, "count", len(events))
}
