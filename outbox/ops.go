package outbox

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrEventNotFound 表示事件不存在、已发布或当前不是可手动重试状态。
var ErrEventNotFound = errors.New("outbox: retryable event not found")

// Stats 是当前发件箱积压和状态统计。
type Stats struct {
	Pending   int64 `json:"pending"`
	Published int64 `json:"published"`
	Failed    int64 `json:"failed"`
	Leased    int64 `json:"leased"`
}

// Stats 汇总未发布、已发布、失败和有效租约数量。
func (r *Relay) Stats(ctx context.Context) (Stats, error) {
	var stats Stats
	now := time.Now()
	queries := []struct {
		target *int64
		where  string
		args   []any
	}{
		{&stats.Pending, "published_at IS NULL", nil},
		{&stats.Published, "published_at IS NOT NULL", nil},
		{&stats.Failed, "published_at IS NULL AND last_error <> ''", nil},
		{&stats.Leased, "published_at IS NULL AND lease_until > ?", []any{now}},
	}
	for _, query := range queries {
		if err := r.db.WithContext(ctx).Model(&Event{}).Where(query.where, query.args...).Count(query.target).Error; err != nil {
			return Stats{}, fmt.Errorf("outbox: stats: %w", err)
		}
	}
	return stats, nil
}

// Get 返回单个发件箱事件，不存在返回 gorm.ErrRecordNotFound。
func (r *Relay) Get(ctx context.Context, id uint64) (Event, error) {
	var event Event
	if err := r.db.WithContext(ctx).First(&event, id).Error; err != nil {
		return Event{}, err
	}
	return event, nil
}

// RetryNow 将失败事件的下次执行时间改为现在并清除旧租约，保留 LastError 供诊断。
// 已发布、不存在或尚未失败的记录返回 ErrEventNotFound。
func (r *Relay) RetryNow(ctx context.Context, id uint64) error {
	result := r.db.WithContext(ctx).Model(&Event{}).
		Where("id = ? AND published_at IS NULL AND last_error <> ''", id).
		Updates(map[string]any{
			"next_attempt_at": time.Now(),
			"lease_token":     "",
			"lease_until":     nil,
		})
	if result.Error != nil {
		return fmt.Errorf("outbox: retry event %d: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrEventNotFound
	}
	return nil
}
