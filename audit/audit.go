// Package audit 将 middleware.AuditEntry 持久化：内置 GORM 存储与异步批量 Sink，
// 避免审计写入拖慢业务请求。
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/storage"
)

// Record 是持久化审计记录，不包含请求/响应体。
type Record struct {
	ID         uint64    `gorm:"primaryKey" json:"id"`
	CreatedAt  time.Time `gorm:"index;not null" json:"created_at"`
	UserID     string    `gorm:"size:128;index" json:"user_id,omitempty"`
	TenantID   string    `gorm:"size:128;index" json:"tenant_id,omitempty"`
	Roles      string    `gorm:"type:text" json:"roles,omitempty"` // JSON array
	Method     string    `gorm:"size:16;not null" json:"method"`
	Path       string    `gorm:"size:512;index" json:"path"`
	Status     int       `gorm:"index;not null" json:"status"`
	DurationMS int64     `json:"duration_ms"`
	ClientIP   string    `gorm:"size:64;index" json:"client_ip,omitempty"`
	RequestID  string    `gorm:"size:128;index" json:"request_id,omitempty"`
}

// TableName 返回审计表名。
func (Record) TableName() string { return "rapidgo_audit_logs" }

// Store 持久化一批审计事件。实现应自行处理重试/超时；Sink 也会做有限重试。
type Store interface {
	Write(ctx context.Context, entries []middleware.AuditEntry) error
}

// GormStore 使用 GORM 保存审计记录。
type GormStore struct {
	db *gorm.DB
}

// NewGormStore 创建 GORM 审计存储。
func NewGormStore(db *gorm.DB) (*GormStore, error) {
	if db == nil {
		return nil, errors.New("audit: gorm db required")
	}
	return &GormStore{db: db}, nil
}

// AutoMigrate 创建/升级审计表。
func (s *GormStore) AutoMigrate() error {
	return s.db.AutoMigrate(&Record{})
}

// Write 批量写入审计记录。
func (s *GormStore) Write(ctx context.Context, entries []middleware.AuditEntry) error {
	if s == nil || s.db == nil {
		return errors.New("audit: gorm store required")
	}
	if len(entries) == 0 {
		return nil
	}
	records := make([]Record, 0, len(entries))
	for _, entry := range entries {
		created := entry.Time
		if created.IsZero() {
			created = time.Now().UTC()
		}
		roles := "[]"
		if len(entry.Roles) > 0 {
			if data, err := json.Marshal(entry.Roles); err == nil {
				roles = string(data)
			}
		}
		records = append(records, Record{
			CreatedAt: created.UTC(), UserID: entry.UserID, TenantID: entry.TenantID,
			Roles: roles, Method: entry.Method, Path: entry.Path, Status: entry.Status,
			DurationMS: entry.DurationMS, ClientIP: entry.ClientIP, RequestID: entry.RequestID,
		})
	}
	if err := s.db.WithContext(ctx).Create(&records).Error; err != nil {
		return fmt.Errorf("audit: write records: %w", err)
	}
	return nil
}

// Filter 是审计查询条件。
type Filter struct {
	UserID     string
	TenantID   string
	Method     string
	PathPrefix string
	RequestID  string
	Status     *int
	Since      *time.Time
	Until      *time.Time
	Offset     int
	Limit      int
}

// List 查询审计记录（按 ID 倒序）并返回总数。
func (s *GormStore) List(ctx context.Context, filter Filter) ([]Record, int64, error) {
	if s == nil || s.db == nil {
		return nil, 0, errors.New("audit: gorm store required")
	}
	query := s.db.WithContext(ctx).Model(&Record{})
	if filter.UserID != "" {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.TenantID != "" {
		query = query.Where("tenant_id = ?", filter.TenantID)
	}
	if filter.Method != "" {
		query = query.Where("method = ?", filter.Method)
	}
	if filter.PathPrefix != "" {
		pattern := escapeLike(filter.PathPrefix) + "%"
		if s.db.Dialector.Name() == "mysql" {
			query = query.Where("path LIKE ?", pattern)
		} else {
			query = query.Where(`path LIKE ? ESCAPE '\'`, pattern)
		}
	}
	if filter.RequestID != "" {
		query = query.Where("request_id = ?", filter.RequestID)
	}
	if filter.Status != nil {
		query = query.Where("status = ?", *filter.Status)
	}
	if filter.Since != nil {
		query = query.Where("created_at >= ?", *filter.Since)
	}
	if filter.Until != nil {
		query = query.Where("created_at < ?", *filter.Until)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("audit: count records: %w", err)
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	var records []Record
	if err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&records).Error; err != nil {
		return nil, 0, fmt.Errorf("audit: list records: %w", err)
	}
	return records, total, nil
}

// PurgeBefore 分批删除 created_at 早于 cutoff 的审计记录，返回本次删除数量。
// limit<=0 使用 1000，最大 10000；调用方可周期调用直到返回 0。
func (s *GormStore) PurgeBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("audit: gorm store required")
	}
	if cutoff.IsZero() {
		return 0, errors.New("audit: cutoff required")
	}
	if limit <= 0 {
		limit = 1000
	}
	if limit > 10000 {
		limit = 10000
	}
	var ids []uint64
	if err := s.db.WithContext(ctx).Model(&Record{}).
		Where("created_at < ?", cutoff.UTC()).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, fmt.Errorf("audit: select expired records: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&Record{})
	if result.Error != nil {
		return 0, fmt.Errorf("audit: purge expired records: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// Archive 将 created_at 早于 cutoff 的审计记录以 NDJSON 归档到 target，然后分批删除。
// 采用至少一次语义：先写对象，再删数据库；Put 失败不会删除源记录。
func (s *GormStore) Archive(ctx context.Context, target storage.Store, prefix string, cutoff time.Time, batchSize int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("audit: gorm store required")
	}
	if target == nil {
		return 0, errors.New("audit: archive target required")
	}
	if cutoff.IsZero() {
		return 0, errors.New("audit: cutoff required")
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	if batchSize > 10000 {
		batchSize = 10000
	}
	if prefix == "" {
		prefix = "audit/"
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	var total int64
	var afterID uint64
	for {
		var records []Record
		query := s.db.WithContext(ctx).Where("created_at < ?", cutoff.UTC()).Order("id ASC").Limit(batchSize)
		if afterID > 0 {
			query = query.Where("id > ?", afterID)
		}
		if err := query.Find(&records).Error; err != nil {
			return total, fmt.Errorf("audit: select archive batch: %w", err)
		}
		if len(records) == 0 {
			return total, nil
		}
		var body bytes.Buffer
		ids := make([]uint64, 0, len(records))
		for _, record := range records {
			data, err := json.Marshal(record)
			if err != nil {
				return total, fmt.Errorf("audit: encode archive record: %w", err)
			}
			body.Write(data)
			body.WriteByte('\n')
			ids = append(ids, record.ID)
		}
		name := fmt.Sprintf("%s%s-%d-%d.ndjson", prefix,
			time.Now().UTC().Format("20060102T150405.000000000"), ids[0], ids[len(ids)-1])
		if _, err := target.Put(ctx, name, bytes.NewReader(body.Bytes()), int64(body.Len())); err != nil {
			return total, fmt.Errorf("audit: archive batch: %w", err)
		}
		digest := sha256.Sum256(body.Bytes())
		checksum := []byte(hex.EncodeToString(digest[:]) + "\n")
		if _, err := target.Put(ctx, name+".sha256", bytes.NewReader(checksum), int64(len(checksum))); err != nil {
			return total, fmt.Errorf("audit: archive checksum: %w", err)
		}
		result := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&Record{})
		if result.Error != nil {
			return total, fmt.Errorf("audit: delete archived batch: %w", result.Error)
		}
		total += result.RowsAffected
		afterID = ids[len(ids)-1]
	}
}

// VerifyArchives 校验 prefix 下全部 NDJSON 归档及其 sidecar，返回校验对象数。
func VerifyArchives(ctx context.Context, target storage.Store, prefix string) (int, error) {
	lister, ok := target.(storage.Lister)
	if !ok {
		return 0, errors.New("audit: archive target does not support listing")
	}
	if prefix == "" {
		prefix = "audit/"
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	after := ""
	verified := 0
	for {
		objects, err := lister.List(ctx, storage.ListOptions{Prefix: prefix, After: after, Limit: 1000})
		if err != nil {
			return verified, fmt.Errorf("audit: list archives: %w", err)
		}
		if len(objects) == 0 {
			return verified, nil
		}
		for _, object := range objects {
			after = object.Key
			if strings.HasSuffix(object.Key, ".sha256") {
				continue
			}
			if err := VerifyArchive(ctx, target, object.Key); err != nil {
				return verified, err
			}
			verified++
		}
	}
}

// VerifyArchive 校验归档对象与其 .sha256 sidecar 是否一致。
func VerifyArchive(ctx context.Context, target storage.Store, key string) error {
	if target == nil {
		return errors.New("audit: archive target required")
	}
	if key == "" {
		return errors.New("audit: archive key required")
	}
	source, _, err := target.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("audit: open archive: %w", err)
	}
	hash := sha256.New()

	_, err = io.Copy(hash, source)
	_ = source.Close()
	if err != nil {
		return fmt.Errorf("audit: read archive: %w", err)
	}
	checksum, _, err := target.Get(ctx, key+".sha256")
	if err != nil {
		return fmt.Errorf("audit: open archive checksum: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(checksum, 256))
	_ = checksum.Close()
	if readErr != nil {
		return fmt.Errorf("audit: read archive checksum: %w", readErr)
	}
	if !strings.EqualFold(strings.TrimSpace(string(data)), hex.EncodeToString(hash.Sum(nil))) {
		return errors.New("audit: archive checksum mismatch")
	}
	return nil
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// SinkOptions 配置异步审计 Sink。
type SinkOptions struct {
	QueueSize     int
	BatchSize     int
	FlushInterval time.Duration
	WriteTimeout  time.Duration
	MaxRetries    int
	RetryBackoff  time.Duration
	Logger        *slog.Logger
}

// Sink 是非阻塞审计写入器：请求线程只入队，后台批量写 Store。
type Sink struct {
	store   Store
	log     *slog.Logger
	queue   chan middleware.AuditEntry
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

// NewSink 创建异步审计写入器。
func NewSink(store Store, opts SinkOptions) (*Sink, error) {
	if store == nil {
		return nil, errors.New("audit: store required")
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
		return nil, errors.New("audit: max retries must not be negative")
	}
	if opts.RetryBackoff <= 0 {
		opts.RetryBackoff = 200 * time.Millisecond
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Sink{
		store: store, log: opts.Logger,
		queue: make(chan middleware.AuditEntry, opts.QueueSize),
		batch: opts.BatchSize, flush: opts.FlushInterval, timeout: opts.WriteTimeout,
		retries: opts.MaxRetries, backoff: opts.RetryBackoff,
	}, nil
}

// Name 组件名。
func (s *Sink) Name() string { return "audit-sink" }

// Handler 返回 middleware.AuditSink；队列满时丢弃并计数，不阻塞请求。
func (s *Sink) Handler() middleware.AuditSink {
	return func(_ context.Context, entry middleware.AuditEntry) {
		if s == nil || s.closed.Load() {
			return
		}
		select {
		case s.queue <- entry:
		default:
			s.dropped.Add(1)
		}
	}
}

// Dropped 返回因队列满而丢弃的事件数。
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
		return errors.New("audit: sink already started")
	}
	s.closed.Store(false)
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	s.started = true
	go s.loop(s.stop, s.done)
	return nil
}

// Stop 停止接收新事件、排空队列并等待写入完成；ctx 到期返回错误。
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
	batch := make([]middleware.AuditEntry, 0, s.batch)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		entries := append([]middleware.AuditEntry(nil), batch...)
		s.writeBatch(entries)
		batch = batch[:0]
	}
	for {
		select {
		case entry := <-s.queue:
			batch = append(batch, entry)
			if len(batch) >= s.batch {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-stop:
			// 排空已入队事件；此时 Handler 已不再接收新事件。
			for {
				select {
				case entry := <-s.queue:
					batch = append(batch, entry)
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

func (s *Sink) writeBatch(entries []middleware.AuditEntry) {
	var err error
	for attempt := 0; attempt <= s.retries; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
		err = s.store.Write(ctx, entries)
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
				// 停止期间不再重试，交给上层记录/告警。
				s.log.Error("audit write failed during shutdown", "err", err, "count", len(entries))
				return
			}
		}
	}
	s.log.Error("audit write failed, events dropped", "err", err, "count", len(entries))
}
