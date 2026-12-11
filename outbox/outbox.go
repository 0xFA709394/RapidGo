// Package outbox 提供事务型消息发件箱，将数据库变更与待发布消息放在同一事务中，
// 再由后台 Relay 以至少一次语义发布到 mq.Bus。
package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/mq"
)

// EventIDHeader 是携带发件箱事件唯一 ID 的消息头，消费者可据此幂等去重。
const EventIDHeader = mq.HeaderEventID

// Event 是一条待投递或已投递的消息。业务通常只需通过 Relay.Enqueue 写入，
// 并将 Event 登记到 orm.DB.AutoMigrate。
type Event struct {
	ID            uint64     `gorm:"primaryKey" json:"id"`
	CreatedAt     time.Time  `json:"created_at"`
	Topic         string     `gorm:"size:255;not null" json:"topic"`
	Key           []byte     `json:"-"`
	Value         []byte     `gorm:"not null" json:"value"`
	Headers       string     `gorm:"type:text" json:"-"`
	Attempts      int        `gorm:"not null" json:"attempts"`
	NextAttemptAt time.Time  `gorm:"index" json:"next_attempt_at"`
	PublishedAt   *time.Time `gorm:"index" json:"published_at,omitempty"`
	LeaseToken    string     `gorm:"size:64" json:"-"`
	LeaseUntil    *time.Time `gorm:"index" json:"-"`
	LastError     string     `gorm:"type:text" json:"last_error,omitempty"`
}

// TableName 返回统一的发件箱表名。
func (Event) TableName() string { return "rapidgo_outbox_events" }

// Options 控制 Relay 的批处理和重试行为。零值使用默认值。
type Options struct {
	BatchSize          int
	PollInterval       time.Duration
	RetryBackoff       time.Duration
	MaxBackoff         time.Duration
	LeaseDuration      time.Duration
	LeaseRenewInterval time.Duration
	MaxPending         int64
	Logger             *slog.Logger
}

// Relay 从数据库领取待发事件并发布到消息总线，实现 rapidgo.Component。
// 多个 Relay 可共享同一张表，租约可避免正常情况下的并发重复投递。
type Relay struct {
	db  *gorm.DB
	bus mq.Bus
	log *slog.Logger

	batchSize          int
	pollInterval       time.Duration
	retryBackoff       time.Duration
	maxBackoff         time.Duration
	leaseDuration      time.Duration
	leaseRenewInterval time.Duration
	maxPending         int64

	metrics *metrics.Metrics
	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
}

// New 创建发件箱中继。调用前需通过 Migrate 或 orm.AutoMigrate 建好 Event 表。
func New(db *gorm.DB, bus mq.Bus, opts Options) (*Relay, error) {
	if db == nil {
		return nil, errors.New("outbox: nil db")
	}
	if bus == nil {
		return nil, errors.New("outbox: nil bus")
	}
	if opts.BatchSize < 0 || opts.PollInterval < 0 || opts.RetryBackoff < 0 || opts.MaxBackoff < 0 || opts.LeaseDuration < 0 || opts.MaxPending < 0 {
		return nil, errors.New("outbox: options must not be negative")
	}
	if opts.BatchSize == 0 {
		opts.BatchSize = 100
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = time.Second
	}
	if opts.RetryBackoff == 0 {
		opts.RetryBackoff = time.Second
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = time.Minute
	}
	if opts.MaxBackoff < opts.RetryBackoff {
		opts.MaxBackoff = opts.RetryBackoff
	}
	if opts.LeaseDuration == 0 {
		opts.LeaseDuration = 30 * time.Second
	}
	if opts.LeaseRenewInterval == 0 {
		opts.LeaseRenewInterval = opts.LeaseDuration / 3
		if opts.LeaseRenewInterval < 10*time.Millisecond {
			opts.LeaseRenewInterval = 10 * time.Millisecond
		}
	}
	if opts.MaxPending == 0 {
		opts.MaxPending = 10000
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Relay{
		db:                 db,
		bus:                bus,
		log:                logx.Component(opts.Logger, "outbox"),
		batchSize:          opts.BatchSize,
		pollInterval:       opts.PollInterval,
		retryBackoff:       opts.RetryBackoff,
		maxBackoff:         opts.MaxBackoff,
		leaseDuration:      opts.LeaseDuration,
		leaseRenewInterval: opts.LeaseRenewInterval,
		maxPending:         opts.MaxPending,
	}, nil
}

// Migrate 创建或更新发件箱表。也可以在应用启动前登记 db.AutoMigrate(&outbox.Event{})。
func (r *Relay) Migrate(ctx context.Context) error {
	if err := r.db.WithContext(ctx).AutoMigrate(&Event{}); err != nil {
		return fmt.Errorf("outbox: migrate: %w", err)
	}
	return nil
}

// Enqueue 在 tx 所在事务中追加消息。tx 回滚时消息一并回滚，提交后由 Relay 异步发布。
// 每次调用生成稳定事件 ID，并通过 x-rapidgo-event-id 消息头传递给消费者。
func (r *Relay) Enqueue(ctx context.Context, tx *gorm.DB, msg mq.Message) error {
	if tx == nil {
		return errors.New("outbox: nil transaction")
	}
	if msg.Topic == "" {
		return errors.New("outbox: topic required")
	}
	headers := make(map[string]string, len(msg.Headers)+1)
	for k, v := range msg.Headers {
		headers[k] = v
	}
	id := uuid.NewString()
	headers[EventIDHeader] = id
	data, err := json.Marshal(headers)
	if err != nil {
		return fmt.Errorf("outbox: marshal headers: %w", err)
	}
	now := time.Now()
	e := Event{
		Topic:         msg.Topic,
		Key:           msg.Key,
		Value:         msg.Value,
		Headers:       string(data),
		NextAttemptAt: now,
	}
	if err := tx.WithContext(ctx).Create(&e).Error; err != nil {
		return fmt.Errorf("outbox: enqueue %s: %w", msg.Topic, err)
	}
	return nil
}

// WithMetrics 绑定 Outbox 积压指标。
func (r *Relay) WithMetrics(m *metrics.Metrics) *Relay {
	r.metrics = m
	return r
}

// Name 组件名。
func (r *Relay) Name() string { return "outbox" }

// Start 启动后台轮询并立即处理一批待投递消息。
func (r *Relay) Start(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return errors.New("outbox: relay already started")
	}
	if err := r.validateReady(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.done = make(chan struct{})
	done := r.done
	go func() {
		defer close(done)
		r.loop(ctx)
	}()
	return nil
}

// Stop 停止轮询并等待正在执行的发布返回，或直到 ctx 到期。
func (r *Relay) Stop(ctx context.Context) error {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel, r.done = nil, nil
	r.mu.Unlock()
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

func (r *Relay) recordStats(ctx context.Context) {
	stats, err := r.Stats(ctx)
	if err != nil {
		return
	}
	r.metrics.RecordOutbox(stats.Pending, stats.Published, stats.Failed, stats.Leased)
}

func (r *Relay) validateReady(ctx context.Context) error {
	var id uint64
	err := r.db.WithContext(ctx).Raw("SELECT id FROM rapidgo_outbox_events LIMIT 1").Scan(&id).Error
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("outbox: schema check failed: %w", err)
	}
	return nil
}

func (r *Relay) loop(ctx context.Context) {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()
	lastStats := time.Time{}
	for {
		if _, err := r.Flush(ctx); err != nil && ctx.Err() == nil {
			r.log.Error("flush failed", "err", err)
		}
		if r.metrics != nil && time.Since(lastStats) >= 15*time.Second {
			r.recordStats(ctx)
			lastStats = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Flush 领取并处理一批到期事件，返回成功发布的数量。
// 单条失败会安排指数退避，不阻塞同批其他消息；返回值 error 聚合本批错误。
func (r *Relay) Flush(ctx context.Context) (int, error) {
	now := time.Now()
	var events []Event
	if err := r.db.WithContext(ctx).
		Where("published_at IS NULL AND next_attempt_at <= ?", now).
		Where("lease_until IS NULL OR lease_until <= ?", now).
		Order("id").Limit(r.batchSize).Find(&events).Error; err != nil {
		return 0, fmt.Errorf("outbox: load events: %w", err)
	}

	published := 0
	var errs []error
	for i := range events {
		e := &events[i]
		claimed, err := r.claim(ctx, e, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !claimed {
			continue
		}
		msg := mq.Message{Topic: e.Topic, Key: e.Key, Value: e.Value}
		if err := json.Unmarshal([]byte(e.Headers), &msg.Headers); err != nil {
			r.fail(ctx, e, fmt.Errorf("decode headers: %w", err), now)
			errs = append(errs, fmt.Errorf("outbox: event %d headers: %w", e.ID, err))
			continue
		}
		started := time.Now()
		stopRenewal := r.renewLease(ctx, e)
		publishErr := r.bus.Publish(ctx, msg)
		stopRenewal()
		r.metrics.RecordOutboxPublish(time.Since(started), publishErr)
		if err := publishErr; err != nil {
			r.fail(ctx, e, err, now)
			errs = append(errs, fmt.Errorf("outbox: publish event %d: %w", e.ID, err))
			continue
		}
		completedAt := time.Now()
		res := r.db.WithContext(ctx).Model(&Event{}).
			Where("id = ? AND lease_token = ? AND published_at IS NULL", e.ID, e.LeaseToken).
			Updates(map[string]any{
				"published_at": &completedAt,
				"lease_token":  "",
				"lease_until":  nil,
				"last_error":   "",
			})
		if res.Error != nil {
			errs = append(errs, fmt.Errorf("outbox: mark event %d published: %w", e.ID, res.Error))
			continue
		}
		if res.RowsAffected == 1 {
			published++
		}
		r.metrics.RecordOutboxAttempts(e.Attempts)
	}
	return published, errors.Join(errs...)
}

func (r *Relay) renewLease(ctx context.Context, e *Event) func() {
	if r.leaseRenewInterval <= 0 || r.leaseDuration <= 0 {
		return func() {}
	}
	renewCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(r.leaseRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				until := time.Now().Add(r.leaseDuration)
				res := r.db.WithContext(renewCtx).Model(&Event{}).
					Where("id = ? AND lease_token = ? AND published_at IS NULL", e.ID, e.LeaseToken).
					Update("lease_until", &until)
				r.metrics.RecordOutboxLeaseRenewal(res.Error == nil && res.RowsAffected == 1)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (r *Relay) claim(ctx context.Context, e *Event, now time.Time) (bool, error) {
	token := uuid.NewString()
	leaseUntil := now.Add(r.leaseDuration)
	res := r.db.WithContext(ctx).Model(&Event{}).
		Where("id = ? AND published_at IS NULL AND next_attempt_at <= ?", e.ID, now).
		Where("lease_until IS NULL OR lease_until <= ?", now).
		Updates(map[string]any{
			"lease_token": token,
			"lease_until": &leaseUntil,
			"attempts":    gorm.Expr("attempts + 1"),
		})
	if res.Error != nil {
		return false, fmt.Errorf("outbox: claim event %d: %w", e.ID, res.Error)
	}
	if res.RowsAffected != 1 {
		r.metrics.RecordOutboxLeaseConflict()
		return false, nil
	}
	e.LeaseToken = token
	e.Attempts++
	return true, nil
}

func (r *Relay) fail(ctx context.Context, e *Event, publishErr error, now time.Time) {
	r.metrics.RecordOutboxAttempts(e.Attempts)
	backoff := r.retryBackoff
	for i := 1; i < e.Attempts && backoff < r.maxBackoff; i++ {
		backoff *= 2
		if backoff >= r.maxBackoff {
			backoff = r.maxBackoff
			break
		}
	}
	if backoff > r.maxBackoff {
		backoff = r.maxBackoff
	}
	next := now.Add(backoff)
	message := publishErr.Error()
	if len(message) > 4000 {
		message = message[:4000]
	}
	if err := r.db.WithContext(ctx).Model(&Event{}).
		Where("id = ? AND lease_token = ? AND published_at IS NULL", e.ID, e.LeaseToken).
		Updates(map[string]any{
			"next_attempt_at": next,
			"lease_token":     "",
			"lease_until":     nil,
			"last_error":      message,
		}).Error; err != nil {
		r.log.Error("record publish failure", "event_id", e.ID, "err", err)
	}
}

// Prune 删除 before 之前已成功投递的事件，返回删除数量。
func (r *Relay) Prune(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("published_at IS NOT NULL AND published_at < ?", before).Delete(&Event{})
	if res.Error != nil {
		return 0, fmt.Errorf("outbox: prune: %w", res.Error)
	}
	return res.RowsAffected, nil
}
