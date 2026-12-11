package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/storage"
)

// MaintenanceOptions 配置审计归档维护任务。
type MaintenanceOptions struct {
	Store     *GormStore
	Target    storage.Store
	Prefix    string
	Retention time.Duration
	Interval  time.Duration
	BatchSize int
	Logger    *slog.Logger
	Metrics   *metrics.Metrics
}

// Maintenance 周期性归档超过保留期的审计记录，实现 rapidgo.Component。
type Maintenance struct {
	store     *GormStore
	target    storage.Store
	prefix    string
	retention time.Duration
	interval  time.Duration
	batch     int
	log       *slog.Logger
	metrics   *metrics.Metrics

	runMu  sync.Mutex
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewMaintenance 创建审计归档维护任务。
func NewMaintenance(opts MaintenanceOptions) (*Maintenance, error) {
	if opts.Store == nil {
		return nil, errors.New("audit: maintenance store required")
	}
	if opts.Target == nil {
		return nil, errors.New("audit: maintenance target required")
	}
	if opts.Retention <= 0 {
		return nil, errors.New("audit: maintenance retention must be positive")
	}
	if opts.Interval <= 0 {
		opts.Interval = 24 * time.Hour
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 1000
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Maintenance{
		store: opts.Store, target: opts.Target, prefix: opts.Prefix,
		retention: opts.Retention, interval: opts.Interval, batch: opts.BatchSize,
		log: logx.Component(opts.Logger, "audit-maintenance"), metrics: opts.Metrics,
	}, nil
}

// Name 组件名。
func (m *Maintenance) Name() string { return "audit-maintenance" }

// Run 执行一次归档，返回归档记录数。
func (m *Maintenance) Run(ctx context.Context) (int64, error) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	cutoff := time.Now().Add(-m.retention)
	archived, err := m.store.Archive(ctx, m.target, m.prefix, cutoff, m.batch)
	m.metrics.RecordArchive("audit", archived, err)
	if err != nil {
		return archived, fmt.Errorf("audit: maintenance archive: %w", err)
	}
	if archived > 0 {
		batches := (archived + int64(m.batch) - 1) / int64(m.batch)
		m.metrics.RecordArchiveObjects("audit", batches*2)
	}
	if archived > 0 {
		m.log.Info("archived expired audit records", "count", archived, "cutoff", cutoff.UTC())
	}
	return archived, nil
}

// Start 启动周期任务并立即执行一次。
func (m *Maintenance) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return errors.New("audit: maintenance already started")
	}
	ctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	done := m.done
	go func() {
		defer close(done)
		m.loop(ctx)
	}()
	return nil
}

func (m *Maintenance) loop(ctx context.Context) {
	m.runOnce(ctx)
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runOnce(ctx)
		}
	}
}

func (m *Maintenance) runOnce(ctx context.Context) {
	if _, err := m.Run(ctx); err != nil && ctx.Err() == nil {
		m.log.Error("audit maintenance failed", "err", err)
	}
}

// Stop 停止周期任务并等待当前归档返回。
func (m *Maintenance) Stop(ctx context.Context) error {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
