// Package inbox 提供数据库事务型消费去重，将消费记录和业务更新原子提交。
package inbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/rapidgo/rapidgo/mq"
)

// ErrPayloadConflict 表示同一事件 ID 被用于不同消息内容。
var ErrPayloadConflict = errors.New("inbox: event payload conflict")

// Record 是已提交的消费者事件记录。
type Record struct {
	ID          uint64    `gorm:"primaryKey"`
	Consumer    string    `gorm:"size:128;not null;uniqueIndex:idx_inbox_consumer_event,priority:1"`
	EventID     string    `gorm:"size:255;not null;uniqueIndex:idx_inbox_consumer_event,priority:2"`
	Topic       string    `gorm:"size:255;not null"`
	PayloadHash string    `gorm:"size:64;not null"`
	CreatedAt   time.Time `gorm:"not null;index"`
}

// TableName 返回统一收件箱表名。
func (Record) TableName() string { return "rapidgo_inbox_records" }

// Store 使用数据库唯一约束实现强消费去重。
type Store struct {
	db *gorm.DB
}

// New 创建数据库 Inbox。
func New(db *gorm.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("inbox: nil db")
	}
	return &Store{db: db}, nil
}

// Migrate 创建或更新收件箱表，也可将 Record 登记到 orm.AutoMigrate。
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.db.WithContext(ctx).AutoMigrate(&Record{}); err != nil {
		return fmt.Errorf("inbox: migrate: %w", err)
	}
	return nil
}

// ConsumeMessage 按 mq.HeaderEventID 消费消息，缺少事件 ID 时返回 mq.ErrEventIDRequired。
func (s *Store) ConsumeMessage(ctx context.Context, consumer string, msg mq.Message, fn func(context.Context, *gorm.DB) error) (bool, error) {
	eventID := msg.Headers[mq.HeaderEventID]
	if eventID == "" {
		return false, mq.ErrEventIDRequired
	}
	return s.Consume(ctx, consumer, msg.Topic, eventID, msg.Value, fn)
}

// Consume 在事务中插入 Consumer+EventID 唯一记录并执行 fn。返回 true 表示本次实际执行，
// false 表示此前已提交过相同事件。fn 或提交失败会回滚业务更新和消费记录，可安全重试。
func (s *Store) Consume(ctx context.Context, consumer, topic, eventID string, payload []byte, fn func(context.Context, *gorm.DB) error) (bool, error) {
	if consumer == "" || eventID == "" {
		return false, errors.New("inbox: consumer and event ID required")
	}
	if fn == nil {
		return false, errors.New("inbox: nil consume function")
	}
	payloadDigest := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(payloadDigest[:])
	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return false, fmt.Errorf("inbox: begin: %w", tx.Error)
	}
	record := Record{Consumer: consumer, EventID: eventID, Topic: topic, PayloadHash: payloadHash, CreatedAt: time.Now().UTC()}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
	if result.Error != nil {
		_ = tx.Rollback().Error
		return false, fmt.Errorf("inbox: insert record: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		_ = tx.Rollback().Error
		var existing Record
		if err := s.db.WithContext(ctx).Where("consumer = ? AND event_id = ?", consumer, eventID).First(&existing).Error; err != nil {
			return false, fmt.Errorf("inbox: load duplicate: %w", err)
		}
		if existing.PayloadHash != payloadHash {
			return false, ErrPayloadConflict
		}
		return false, nil
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback().Error
		return false, fmt.Errorf("inbox: consume %s: %w", eventID, err)
	}
	if err := tx.Commit().Error; err != nil {
		return false, fmt.Errorf("inbox: commit %s: %w", eventID, err)
	}
	return true, nil
}

// Prune 删除 before 之前创建的消费记录，返回删除数量。保留期应覆盖最大消息重放周期。
func (s *Store) Prune(ctx context.Context, before time.Time) (int64, error) {
	result := s.db.WithContext(ctx).Where("created_at < ?", before).Delete(&Record{})
	if result.Error != nil {
		return 0, fmt.Errorf("inbox: prune: %w", result.Error)
	}
	return result.RowsAffected, nil
}
