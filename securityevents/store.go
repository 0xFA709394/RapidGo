package securityevents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/storage"
)

// Record 是持久化的安全事件，不包含请求体或敏感 Header。
type Record struct {
	ID        uint64    `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `gorm:"index;not null" json:"created_at"`
	Reason    string    `gorm:"size:64;index;not null" json:"reason"`
	UserID    string    `gorm:"size:128;index" json:"user_id,omitempty"`
	TenantID  string    `gorm:"size:128;index" json:"tenant_id,omitempty"`
	Method    string    `gorm:"size:16" json:"method"`
	Path      string    `gorm:"size:512;index" json:"path"`
	Status    int       `gorm:"index" json:"status"`
	ClientIP  string    `gorm:"size:64;index" json:"client_ip,omitempty"`
	RequestID string    `gorm:"size:128;index" json:"request_id,omitempty"`
}

// TableName 返回安全事件表名。
func (Record) TableName() string { return "rapidgo_security_events" }

// ExportObserver 在导出完成时回调，可用于审计/安全事件；应快速返回。
type ExportObserver func(format string, filter Filter, rows int64, err error)

// GormStore 使用 GORM 批量写入安全事件，可直接作为 Sink 的 Store。
type GormStore struct {
	db *gorm.DB

	mu             sync.RWMutex
	exportObserver ExportObserver
	exportTimeout  time.Duration
	metrics        *metrics.Metrics
}

// NewGormStore 创建安全事件 GORM 存储。
func NewGormStore(db *gorm.DB) (*GormStore, error) {
	if db == nil {
		return nil, errors.New("securityevents: gorm db required")
	}
	return &GormStore{db: db}, nil
}

// SetExportObserverTimeout 限制观察者同步执行时间；0 表示不限制。
// 超时后观察者 goroutine 可能继续运行，观察者必须自行避免永久阻塞。
func (s *GormStore) SetExportObserverTimeout(d time.Duration) {
	s.mu.Lock()
	s.exportTimeout = d
	s.mu.Unlock()
}

// WithMetrics 绑定导出观察者指标。
func (s *GormStore) WithMetrics(m *metrics.Metrics) *GormStore {
	s.mu.Lock()
	s.metrics = m
	s.mu.Unlock()
	return s
}

// SetExportObserver 设置导出观察者。
func (s *GormStore) SetExportObserver(observer ExportObserver) {
	s.mu.Lock()
	s.exportObserver = observer
	s.mu.Unlock()
}

func (s *GormStore) notifyExport(format string, filter Filter, rows int64, err error) {
	s.mu.RLock()
	observer := s.exportObserver
	s.mu.RUnlock()
	if observer != nil {
		call := func() {
			defer func() { _ = recover() }()
			observer(format, filter, rows, err)
		}
		s.mu.RLock()
		timeout := s.exportTimeout
		s.mu.RUnlock()
		if timeout <= 0 {
			call()
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			call()
		}()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			s.mu.RLock()
			metrics := s.metrics
			s.mu.RUnlock()
			metrics.RecordSecurityExportTimeout()
		}
	}
}

// AutoMigrate 创建/升级安全事件表。
func (s *GormStore) AutoMigrate() error {
	if s == nil || s.db == nil {
		return errors.New("securityevents: gorm store required")
	}
	return s.db.AutoMigrate(&Record{})
}

// PurgeBefore 分批删除 created_at 早于 cutoff 的安全事件，返回本次删除数量。
// limit<=0 使用 1000，最大 10000。
func (s *GormStore) PurgeBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("securityevents: gorm store required")
	}
	if cutoff.IsZero() {
		return 0, errors.New("securityevents: cutoff required")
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
		return 0, fmt.Errorf("securityevents: select expired records: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&Record{})
	if result.Error != nil {
		return 0, fmt.Errorf("securityevents: purge expired records: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// ErrNotFound 表示安全事件不存在。
var ErrNotFound = errors.New("securityevents: record not found")

// Get 按 ID 返回单条安全事件。
func (s *GormStore) Get(ctx context.Context, id uint64) (Record, error) {
	if s == nil || s.db == nil {
		return Record{}, errors.New("securityevents: gorm store required")
	}
	var record Record
	if err := s.db.WithContext(ctx).First(&record, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Record{}, ErrNotFound
		}
		return Record{}, fmt.Errorf("securityevents: get record: %w", err)
	}
	return record, nil
}

// GroupCount 是按指定字段聚合的事件数。
type GroupCount struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// CountBy 按白名单字段（reason/status/tenant_id/client_ip/method）聚合事件。
func (s *GormStore) CountBy(ctx context.Context, field string, since, until *time.Time) ([]GroupCount, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("securityevents: gorm store required")
	}
	switch field {
	case "reason", "status", "tenant_id", "client_ip", "method":
	default:
		return nil, fmt.Errorf("securityevents: unsupported group field %q", field)
	}
	query := s.db.WithContext(ctx).Model(&Record{})
	if since != nil {
		query = query.Where("created_at >= ?", *since)
	}
	if until != nil {
		query = query.Where("created_at < ?", *until)
	}
	var counts []GroupCount
	if err := query.Select(field + " AS value, COUNT(*) AS count").Group(field).
		Order("count DESC, value ASC").Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("securityevents: count by %s: %w", field, err)
	}
	return counts, nil
}

// ReasonCount 是按 reason 聚合的事件数。
type ReasonCount struct {
	Reason string `json:"reason"`
	Count  int64  `json:"count"`
}

// CountByReason 按 reason 聚合指定时间范围内的事件，按数量倒序。
func (s *GormStore) CountByReason(ctx context.Context, since, until *time.Time) ([]ReasonCount, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("securityevents: gorm store required")
	}
	groups, err := s.CountBy(ctx, "reason", since, until)
	if err != nil {
		return nil, err
	}
	counts := make([]ReasonCount, 0, len(groups))
	for _, group := range groups {
		counts = append(counts, ReasonCount{Reason: group.Value, Count: group.Count})
	}
	return counts, nil
}

// Filter 是安全事件查询条件。
type Filter struct {
	Reason     string
	UserID     string
	TenantID   string
	PathPrefix string
	RequestID  string
	Status     *int
	Since      *time.Time
	Until      *time.Time
	Offset     int
	Limit      int
	// MaxRecords 限制导出条数（0=不限制），仅 ExportNDJSON/ExportCSV 使用。
	MaxRecords int
}

// List 查询安全事件（按 ID 倒序）并返回总数。
func (s *GormStore) List(ctx context.Context, filter Filter) ([]Record, int64, error) {
	if s == nil || s.db == nil {
		return nil, 0, errors.New("securityevents: gorm store required")
	}
	query := s.filtered(ctx, filter)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("securityevents: count records: %w", err)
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
		return nil, 0, fmt.Errorf("securityevents: list records: %w", err)
	}
	return records, total, nil
}

// ExportNDJSON 按过滤条件分批导出安全事件为 NDJSON，返回导出条数。
func (s *GormStore) ExportNDJSON(ctx context.Context, filter Filter, w io.Writer, batchSize int) (total int64, err error) {
	defer func() { s.notifyExport("ndjson", filter, total, err) }()
	if s == nil || s.db == nil {
		return 0, errors.New("securityevents: gorm store required")
	}
	if w == nil {
		return 0, errors.New("securityevents: export writer required")
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	if batchSize > 10000 {
		batchSize = 10000
	}
	maxRecords := filter.MaxRecords
	if maxRecords < 0 {
		maxRecords = 0
	}
	var afterID uint64
	encoder := json.NewEncoder(w)
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		limit := batchSize
		if maxRecords > 0 {
			remaining := maxRecords - int(total)
			if remaining <= 0 {
				return total, nil
			}
			if remaining < limit {
				limit = remaining
			}
		}
		query := s.filtered(ctx, filter).Order("id ASC").Limit(limit)
		if afterID > 0 {
			query = query.Where("id > ?", afterID)
		}
		var records []Record
		if err := query.Find(&records).Error; err != nil {
			return total, fmt.Errorf("securityevents: export batch: %w", err)
		}
		if len(records) == 0 {
			return total, nil
		}
		for _, record := range records {
			if err := encoder.Encode(record); err != nil {
				return total, fmt.Errorf("securityevents: encode export: %w", err)
			}
			total++
			afterID = record.ID
		}
	}
}

// ExportCSV 按过滤条件分批导出安全事件为 CSV，返回导出条数。
func (s *GormStore) ExportCSV(ctx context.Context, filter Filter, w io.Writer, batchSize int) (total int64, err error) {
	defer func() { s.notifyExport("csv", filter, total, err) }()
	if s == nil || s.db == nil {
		return 0, errors.New("securityevents: gorm store required")
	}
	if w == nil {
		return 0, errors.New("securityevents: export writer required")
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	if batchSize > 10000 {
		batchSize = 10000
	}
	writer := csv.NewWriter(w)
	if err := writer.Write([]string{"id", "created_at", "reason", "user_id", "tenant_id",
		"method", "path", "status", "client_ip", "request_id"}); err != nil {
		return 0, err
	}
	maxRecords := filter.MaxRecords
	if maxRecords < 0 {
		maxRecords = 0
	}
	var afterID uint64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		limit := batchSize
		if maxRecords > 0 {
			remaining := maxRecords - int(total)
			if remaining <= 0 {
				return total, nil
			}
			if remaining < limit {
				limit = remaining
			}
		}
		query := s.filtered(ctx, filter).Order("id ASC").Limit(limit)
		if afterID > 0 {
			query = query.Where("id > ?", afterID)
		}
		var records []Record
		if err := query.Find(&records).Error; err != nil {
			return total, fmt.Errorf("securityevents: export batch: %w", err)
		}
		if len(records) == 0 {
			writer.Flush()
			if err := writer.Error(); err != nil {
				return total, err
			}
			return total, nil
		}
		for _, record := range records {
			row := []string{
				strconv.FormatUint(record.ID, 10), record.CreatedAt.UTC().Format(time.RFC3339Nano),
				csvSafe(record.Reason), csvSafe(record.UserID), csvSafe(record.TenantID),
				csvSafe(record.Method), csvSafe(record.Path), strconv.Itoa(record.Status),
				csvSafe(record.ClientIP), csvSafe(record.RequestID),
			}
			if err := writer.Write(row); err != nil {
				return total, fmt.Errorf("securityevents: encode export: %w", err)
			}
			total++
			afterID = record.ID
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			return total, err
		}
	}
}

func csvSafe(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	default:
		return value
	}
}

func trendBucketCount(since, until time.Time, step time.Duration) (int, error) {
	if step <= 0 {
		return 0, errors.New("securityevents: trend step must be positive")
	}
	if since.IsZero() || until.IsZero() || !since.Before(until) {
		return 0, errors.New("securityevents: invalid trend range")
	}
	buckets := int(until.Sub(since) / step)
	if since.Add(time.Duration(buckets) * step).Before(until) {
		buckets++
	}
	if buckets <= 0 || buckets > 10000 {
		return 0, errors.New("securityevents: trend range too large")
	}
	return buckets, nil
}

func (s *GormStore) filtered(ctx context.Context, filter Filter) *gorm.DB {
	query := s.db.WithContext(ctx).Model(&Record{})
	if filter.Reason != "" {
		query = query.Where("reason = ?", filter.Reason)
	}
	if filter.UserID != "" {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.TenantID != "" {
		query = query.Where("tenant_id = ?", filter.TenantID)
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
	return query
}

func escapeLike(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// Archive 将 created_at 早于 cutoff 的安全事件以 NDJSON 归档到 target 后分批删除。
// 先写数据与 .sha256 sidecar，成功后才删除源记录。
func (s *GormStore) Archive(ctx context.Context, target storage.Store, prefix string, cutoff time.Time, batchSize int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("securityevents: gorm store required")
	}
	if target == nil {
		return 0, errors.New("securityevents: archive target required")
	}
	if cutoff.IsZero() {
		return 0, errors.New("securityevents: cutoff required")
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	if batchSize > 10000 {
		batchSize = 10000
	}
	if prefix == "" {
		prefix = "security-events/"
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
			return total, fmt.Errorf("securityevents: select archive batch: %w", err)
		}
		if len(records) == 0 {
			return total, nil
		}
		var body bytes.Buffer
		ids := make([]uint64, 0, len(records))
		for _, record := range records {
			data, err := json.Marshal(record)
			if err != nil {
				return total, fmt.Errorf("securityevents: encode archive record: %w", err)
			}
			body.Write(data)
			body.WriteByte('\n')
			ids = append(ids, record.ID)
		}
		name := fmt.Sprintf("%s%s-%d-%d.ndjson", prefix,
			time.Now().UTC().Format("20060102T150405.000000000"), ids[0], ids[len(ids)-1])
		if _, err := target.Put(ctx, name, bytes.NewReader(body.Bytes()), int64(body.Len())); err != nil {
			return total, fmt.Errorf("securityevents: archive batch: %w", err)
		}
		digest := sha256.Sum256(body.Bytes())
		checksum := []byte(hex.EncodeToString(digest[:]) + "\n")
		if _, err := target.Put(ctx, name+".sha256", bytes.NewReader(checksum), int64(len(checksum))); err != nil {
			return total, fmt.Errorf("securityevents: archive checksum: %w", err)
		}
		result := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&Record{})
		if result.Error != nil {
			return total, fmt.Errorf("securityevents: delete archived batch: %w", result.Error)
		}
		total += result.RowsAffected
		afterID = ids[len(ids)-1]
	}
}

// VerifyArchive 校验安全事件归档与 `.sha256` sidecar。
func VerifyArchive(ctx context.Context, target storage.Store, key string) error {
	return storage.VerifyChecksum(ctx, target, key)
}

// VerifyArchives 校验 prefix 下全部安全事件归档。
func VerifyArchives(ctx context.Context, target storage.Store, prefix string) (int, error) {
	return storage.VerifyChecksums(ctx, target, prefix)
}

// Write 批量写入安全事件。
func (s *GormStore) Write(ctx context.Context, events []middleware.SecurityEvent) error {
	if s == nil || s.db == nil {
		return errors.New("securityevents: gorm store required")
	}
	if len(events) == 0 {
		return nil
	}
	records := make([]Record, 0, len(events))
	for _, event := range events {
		created := event.Time
		if created.IsZero() {
			created = time.Now().UTC()
		}
		records = append(records, Record{
			CreatedAt: created.UTC(), Reason: event.Reason, UserID: event.UserID,
			TenantID: event.TenantID, Method: event.Method, Path: event.Path,
			Status: event.Status, ClientIP: event.ClientIP, RequestID: event.RequestID,
		})
	}
	if err := s.db.WithContext(ctx).Create(&records).Error; err != nil {
		return fmt.Errorf("securityevents: write records: %w", err)
	}
	return nil
}

// TrendPoint 是安全事件时间序列的一个桶。
type TrendPoint struct {
	Start time.Time `json:"start"`
	Count int64     `json:"count"`
}

// TrendSeries 是某个分组值的时间序列。
type TrendSeries struct {
	Value  string       `json:"value"`
	Points []TrendPoint `json:"points"`
}

// TrendBy 按白名单字段分组的连续时间桶统计。
func (s *GormStore) TrendBy(ctx context.Context, field string, since, until time.Time, step time.Duration) ([]TrendSeries, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("securityevents: gorm store required")
	}
	switch field {
	case "reason", "status", "tenant_id", "client_ip", "method":
	default:
		return nil, fmt.Errorf("securityevents: unsupported group field %q", field)
	}
	buckets, err := trendBucketCount(since, until, step)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		CreatedAt time.Time
		Value     string
	}
	if err := s.db.WithContext(ctx).Model(&Record{}).
		Select("created_at, "+field+" AS value").
		Where("created_at >= ? AND created_at < ?", since.UTC(), until.UTC()).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("securityevents: trend by %s: %w", field, err)
	}
	series := map[string][]TrendPoint{}
	for _, row := range rows {
		points, ok := series[row.Value]
		if !ok {
			points = make([]TrendPoint, buckets)
			for i := range points {
				points[i].Start = since.UTC().Add(time.Duration(i) * step)
			}
			series[row.Value] = points
		}
		index := int(row.CreatedAt.UTC().Sub(since.UTC()) / step)
		if index >= 0 && index < buckets {
			points[index].Count++
		}
	}
	values := make([]string, 0, len(series))
	for value := range series {
		values = append(values, value)
	}
	if len(values) > 1000 {
		return nil, errors.New("securityevents: too many trend series")
	}
	sort.Strings(values)
	out := make([]TrendSeries, 0, len(values))
	for _, value := range values {
		out = append(out, TrendSeries{Value: value, Points: series[value]})
	}
	return out, nil
}

// Trend 按 step 对齐的时间桶统计事件数；返回连续桶（含 0）。
func (s *GormStore) Trend(ctx context.Context, since, until time.Time, step time.Duration) ([]TrendPoint, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("securityevents: gorm store required")
	}
	buckets, err := trendBucketCount(since, until, step)
	if err != nil {
		return nil, err
	}
	var times []time.Time
	if err := s.db.WithContext(ctx).Model(&Record{}).
		Where("created_at >= ? AND created_at < ?", since.UTC(), until.UTC()).
		Pluck("created_at", &times).Error; err != nil {
		return nil, fmt.Errorf("securityevents: trend query: %w", err)
	}
	points := make([]TrendPoint, buckets)
	for i := range points {
		points[i].Start = since.UTC().Add(time.Duration(i) * step)
	}
	for _, at := range times {
		index := int(at.UTC().Sub(since.UTC()) / step)
		if index >= 0 && index < len(points) {
			points[index].Count++
		}
	}
	return points, nil
}

// LogExportObserver 返回把导出结果写入结构化日志的观察者。
func LogExportObserver(log *slog.Logger) ExportObserver {
	if log == nil {
		log = slog.Default()
	}
	return func(format string, filter Filter, rows int64, err error) {
		attrs := []any{
			"format", format, "rows", rows, "reason", filter.Reason,
			"user_id", filter.UserID, "tenant_id", filter.TenantID,
			"request_id", filter.RequestID, "max_records", filter.MaxRecords,
		}
		if filter.Status != nil {
			attrs = append(attrs, "status", *filter.Status)
		}
		if err != nil {
			log.Warn("security events export failed", append(attrs, "err", err)...)
			return
		}
		log.Info("security events exported", attrs...)
	}
}

// MultiExportObserver 按顺序调用多个导出观察者，nil 会被忽略。
func MultiExportObserver(observers ...ExportObserver) ExportObserver {
	active := make([]ExportObserver, 0, len(observers))
	for _, observer := range observers {
		if observer != nil {
			active = append(active, observer)
		}
	}
	return func(format string, filter Filter, rows int64, err error) {
		for _, observer := range active {
			func() {
				defer func() { _ = recover() }()
				observer(format, filter, rows, err)
			}()
		}
	}
}
