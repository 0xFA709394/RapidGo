// Package worker 提供有界内存队列和固定并发度的后台任务池，实现 rapidgo.Component。
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

var (
	// ErrNotRunning 表示任务池尚未启动。
	ErrNotRunning = errors.New("worker: pool not running")
	// ErrStopped 表示任务池已停止接收新任务。
	ErrStopped = errors.New("worker: pool stopped")
	// ErrNilTask 表示提交了新空任务。
	ErrNilTask = errors.New("worker: nil task")
)

// Task 是后台执行函数，返回错误时可根据配置重试。
type Task func(ctx context.Context) error

// FailureHandler 在任务耗尽全部尝试后接收最终错误；成功或退避期间取消不会触发。
type FailureHandler func(name string, attempts int, err error)

// Options 控制 Worker Pool 的并发、队列和重试行为。零值使用默认值。
type Options struct {
	Workers        int
	QueueSize      int
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	TaskTimeout    time.Duration
	OnFailure      FailureHandler
	Logger         *slog.Logger
}

type job struct {
	name string
	task Task
}

// Pool 是单进程后台任务池。队列和任务不持久化，进程崩溃后未完成任务会丢失。
type Pool struct {
	workers        int
	maxAttempts    int
	initialBackoff time.Duration
	maxBackoff     time.Duration
	taskTimeout    time.Duration
	onFailure      FailureHandler
	log            *slog.Logger
	jobs           chan job
	active         atomic.Int64
	succeeded      atomic.Uint64
	failed         atomic.Uint64
	retries        atomic.Uint64

	mu        sync.RWMutex
	started   bool
	accepting bool
	stopCh    chan struct{}
	drainCh   chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}

	submitters     sync.WaitGroup
	workersStopped bool

	metrics     *metrics.Metrics
	statsStop   chan struct{}
	statsWG     sync.WaitGroup
	statsMu     sync.Mutex
	lastSuccess uint64
	lastFailed  uint64
	lastRetries uint64
}

// New 创建任务池。默认 4 个 worker、队列容量 256、失败不重试。
func New(opts Options) (*Pool, error) {
	if opts.Workers < 0 || opts.QueueSize < 0 || opts.MaxAttempts < 0 || opts.InitialBackoff < 0 || opts.MaxBackoff < 0 || opts.TaskTimeout < 0 {
		return nil, errors.New("worker: options must not be negative")
	}
	if opts.Workers == 0 {
		opts.Workers = 4
	}
	if opts.QueueSize == 0 {
		opts.QueueSize = 256
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 1
	}
	if opts.InitialBackoff == 0 {
		opts.InitialBackoff = 100 * time.Millisecond
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = time.Second
	}
	if opts.MaxBackoff < opts.InitialBackoff {
		opts.MaxBackoff = opts.InitialBackoff
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Pool{
		workers:        opts.Workers,
		maxAttempts:    opts.MaxAttempts,
		initialBackoff: opts.InitialBackoff,
		maxBackoff:     opts.MaxBackoff,
		taskTimeout:    opts.TaskTimeout,
		onFailure:      opts.OnFailure,
		log:            logx.Component(opts.Logger, "worker"),
		jobs:           make(chan job, opts.QueueSize),
	}, nil
}

// WithMetrics 绑定 Worker Pool 指标。
func (p *Pool) WithMetrics(m *metrics.Metrics) *Pool {
	p.metrics = m
	return p
}

// Name 组件名。
func (p *Pool) Name() string { return "worker" }

// Start 启动固定数量的 worker。任务池只能启动一次。
func (p *Pool) Start(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return errors.New("worker: pool already started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.started, p.accepting = true, true
	p.stopCh = make(chan struct{})
	p.drainCh = make(chan struct{})
	p.done = make(chan struct{})
	p.cancel = cancel
	var wg sync.WaitGroup
	wg.Add(p.workers)
	for i := 0; i < p.workers; i++ {
		go func() {
			defer wg.Done()
			p.work(ctx)
		}()
	}
	go func() {
		wg.Wait()
		close(p.done)
	}()
	if p.metrics != nil {
		stop := make(chan struct{})
		p.statsStop = stop
		p.statsWG.Add(1)
		go p.collectStats(stop)
	}
	return nil
}

// Submit 提交任务；队列满时阻塞，直到有容量、任务池停止或调用方 Context 取消。
func (p *Pool) Submit(ctx context.Context, name string, task Task) error {
	if task == nil {
		return ErrNilTask
	}
	p.mu.RLock()
	if !p.started {
		p.mu.RUnlock()
		return ErrNotRunning
	}
	if !p.accepting {
		p.mu.RUnlock()
		return ErrStopped
	}
	stopCh := p.stopCh
	p.submitters.Add(1)
	p.mu.RUnlock()
	defer p.submitters.Done()
	if name == "" {
		name = "task"
	}
	select {
	case p.jobs <- job{name: name, task: task}:
		return nil
	case <-stopCh:
		return ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop 停止接收任务并等待已接受任务排空；ctx 到期时取消任务并返回超时错误。
func (p *Pool) Stop(ctx context.Context) error {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	if p.accepting {
		p.accepting = false
		close(p.stopCh)
	}
	cancel, done := p.cancel, p.done
	p.mu.Unlock()

	if stop := p.statsStop; stop != nil {
		close(stop)
		p.statsStop = nil
		p.statsWG.Wait()
	}
	p.submitters.Wait()
	p.mu.Lock()
	if !p.workersStopped {
		p.workersStopped = true
		close(p.drainCh)
	}
	p.mu.Unlock()

	select {
	case <-done:
		cancel()
		return nil
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (p *Pool) collectStats(stop <-chan struct{}) {
	defer p.statsWG.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	p.CollectMetrics()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			p.CollectMetrics()
		}
	}
}

// CollectMetrics 立即刷新一次 Worker Pool 指标。
func (p *Pool) CollectMetrics() {
	if p.metrics == nil {
		return
	}
	p.statsMu.Lock()
	defer p.statsMu.Unlock()
	stats := p.Stats()
	succeeded := stats.Succeeded - p.lastSuccess
	failed := stats.Failed - p.lastFailed
	retries := stats.Retries - p.lastRetries
	p.lastSuccess, p.lastFailed, p.lastRetries = stats.Succeeded, stats.Failed, stats.Retries
	p.metrics.RecordWorker(int(stats.Active), stats.Queue, succeeded, failed, retries)
}

func (p *Pool) work(ctx context.Context) {
	for {
		select {
		case task := <-p.jobs:
			p.execute(ctx, task)
		case <-p.drainCh:
			p.drain(ctx)
			return
		case <-ctx.Done():
			return
		}
	}
}

func (p *Pool) drain(ctx context.Context) {
	for {
		select {
		case task := <-p.jobs:
			p.execute(ctx, task)
		case <-ctx.Done():
			return
		default:
			return
		}
	}
}

func (p *Pool) execute(ctx context.Context, task job) {
	p.active.Add(1)
	defer p.active.Add(-1)
	for attempt := 1; attempt <= p.maxAttempts; attempt++ {
		if attempt > 1 {
			p.retries.Add(1)
		}
		err := p.executeAttempt(ctx, task)
		if err == nil {
			p.succeeded.Add(1)
			return
		}
		if attempt == p.maxAttempts {
			p.failed.Add(1)
			p.log.Error("task failed", "task", task.name, "attempt", attempt, "err", err)
			p.notifyFailure(task, attempt, err)
			return
		}
		backoff := taskBackoff(p.initialBackoff, p.maxBackoff, attempt)
		p.log.Warn("task failed, retrying", "task", task.name, "attempt", attempt, "backoff", backoff, "err", err)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (p *Pool) notifyFailure(task job, attempts int, err error) {
	if p.onFailure == nil {
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			p.log.Error("failure handler panic", "task", task.name, "panic", recovered)
		}
	}()
	p.onFailure(task.name, attempts, err)
}

func (p *Pool) executeAttempt(ctx context.Context, task job) error {
	if p.taskTimeout <= 0 {
		return callTask(ctx, task.task)
	}
	taskCtx, cancel := context.WithTimeout(ctx, p.taskTimeout)
	defer cancel()
	return callTask(taskCtx, task.task)
}

func callTask(ctx context.Context, task Task) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("worker: task panic: %v", recovered)
		}
	}()
	return task(ctx)
}

func taskBackoff(initial, maximum time.Duration, attempt int) time.Duration {
	backoff := initial
	for i := 1; i < attempt && backoff < maximum; i++ {
		if backoff > maximum/2 {
			return maximum
		}
		backoff *= 2
	}
	if backoff > maximum {
		return maximum
	}
	return backoff
}
