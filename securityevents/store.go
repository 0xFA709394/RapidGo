package securityevents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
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

// GormStore 使用 GORM 批量写入安全事件，可直接作为 Sink 的 Store。
type GormStore struct{ db *gorm.DB }

// NewGormStore 创建安全事件 GORM 存储。
func NewGormStore(db *gorm.DB) (*GormStore, error) {
	if db == nil {
		return nil, errors.New("securityevents: gorm db required")
	}
	return &GormStore{db: db}, nil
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
