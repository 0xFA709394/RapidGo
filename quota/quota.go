// Package quota 提供按小时/天/月固定窗口的用量配额：Redis 原子扣减、内存实现与
// HTTP 中间件，适合 API 调用量、短信条数、AI token 等配额控制。
package quota

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Period 是配额窗口。
type Period string

const (
	PeriodHour  Period = "hour"
	PeriodDay   Period = "day"
	PeriodMonth Period = "month"
)

// Decision 是一次配额扣减结果。
type Decision struct {
	Allowed   bool
	Limit     int64
	Used      int64
	Remaining int64
	ResetAt   time.Time
}

// TakeResult 是 Store 的原子扣减结果。
type TakeResult struct {
	Allowed bool
	Used    int64
}

// Store 原子扣减配额；ttl 是 key 距离窗口结束的时间。
type Store interface {
	Take(ctx context.Context, key string, limit, cost int64, ttl time.Duration) (TakeResult, error)
	Reset(ctx context.Context, key string) error
}

// Manager 负责窗口分桶、配额规则与结果组装。
type Manager struct {
	store  Store
	prefix string
	now    func() time.Time
}

// Option 配置 Manager。
type Option func(*Manager)

// WithNow 设置时钟（测试用）。
func WithNow(now func() time.Time) Option {
	return func(m *Manager) {
		if now != nil {
			m.now = now
		}
	}
}

// New 创建配额管理器。
func New(store Store, prefix string, opts ...Option) (*Manager, error) {
	if store == nil {
		return nil, errors.New("quota: store required")
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "quota"
	}
	m := &Manager{store: store, prefix: prefix, now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m, nil
}

// Take 扣减 cost 配额；超限时不扣减。
func (m *Manager) Take(ctx context.Context, key string, limit int64, period Period, cost int64) (Decision, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Decision{}, errors.New("quota: key required")
	}
	if limit <= 0 {
		return Decision{}, errors.New("quota: limit must be positive")
	}
	if cost <= 0 {
		return Decision{}, errors.New("quota: cost must be positive")
	}
	now := m.now().UTC()
	start, end, err := window(now, period)
	if err != nil {
		return Decision{}, err
	}
	bucket := m.prefix + ":" + key + ":" + string(period) + ":" + strconv.FormatInt(start.Unix(), 10)
	ttl := end.Sub(now)
	if ttl <= 0 {
		ttl = time.Second
	}
	result, err := m.store.Take(ctx, bucket, limit, cost, ttl)
	if err != nil {
		return Decision{}, err
	}
	remaining := limit - result.Used
	if remaining < 0 {
		remaining = 0
	}
	return Decision{
		Allowed: result.Allowed, Limit: limit, Used: result.Used,
		Remaining: remaining, ResetAt: end,
	}, nil
}

// Reset 清除指定 key 在当前窗口的用量。period 用于定位窗口；为空时只按 key 前缀
// 无法精确匹配，调用方应传入 period。
func (m *Manager) Reset(ctx context.Context, key string, period Period) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("quota: key required")
	}
	start, _, err := window(m.now().UTC(), period)
	if err != nil {
		return err
	}
	bucket := m.prefix + ":" + key + ":" + string(period) + ":" + strconv.FormatInt(start.Unix(), 10)
	return m.store.Reset(ctx, bucket)
}

func window(now time.Time, period Period) (time.Time, time.Time, error) {
	now = now.UTC()
	switch period {
	case PeriodHour:
		start := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, time.UTC)
		return start, start.Add(time.Hour), nil
	case PeriodDay:
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		return start, start.AddDate(0, 0, 1), nil
	case PeriodMonth:
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return start, start.AddDate(0, 1, 0), nil
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("quota: invalid period %q", period)
	}
}

// ---- memory store ----

type memoryEntry struct {
	used    int64
	expires time.Time
}

// MemoryStore 是进程内配额存储，适合单实例/测试。
type MemoryStore struct {
	mu      sync.Mutex
	entries map[string]memoryEntry
}

// NewMemoryStore 创建内存配额存储。
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{entries: map[string]memoryEntry{}}
}

// Take 原子扣减内存配额。
func (s *MemoryStore) Take(_ context.Context, key string, limit, cost int64, ttl time.Duration) (TakeResult, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if !ok || now.After(entry.expires) {
		entry = memoryEntry{expires: now.Add(ttl)}
	}
	if entry.used+cost > limit {
		s.entries[key] = entry
		return TakeResult{Allowed: false, Used: entry.used}, nil
	}
	entry.used += cost
	s.entries[key] = entry
	return TakeResult{Allowed: true, Used: entry.used}, nil
}

// Reset 删除 key。
func (s *MemoryStore) Reset(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.entries, key)
	s.mu.Unlock()
	return nil
}
