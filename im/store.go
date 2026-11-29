package im

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// StoredMessage 落库消息（同时是历史同步 API 的形状）。
// 私聊消息 Room 为合成房间（"p:<按字典序的双方>"），To 为接收者。
type StoredMessage struct {
	ID        string    `json:"id" gorm:"primaryKey;size:40"`
	Room      string    `json:"room" gorm:"size:128;index:idx_im_room_id,priority:1"`
	From      string    `json:"from" gorm:"column:sender;size:64"`
	To        string    `json:"to,omitempty" gorm:"column:recipient;size:64;index"` // 私聊接收者，房间消息为空
	Payload   string    `json:"payload" gorm:"type:text"`                           // ChatPayload JSON
	CreatedAt time.Time `json:"created_at"`
}

// MessageStore 消息持久化接口。业务可实现该接口接入自有存储。
type MessageStore interface {
	Save(ctx context.Context, msg *StoredMessage) error
	// Fetch 返回 room 内最近 limit 条消息（升序排列，便于客户端直接渲染）；
	// sinceID 非空时返回该 ID 之后（增量）的消息，同样升序。
	Fetch(ctx context.Context, room, sinceID string, limit int) ([]StoredMessage, error)
	// FetchPrivate 返回与 userID 相关的最近 limit 条私聊消息
	// （发送或接收，升序），用于连接建立时的离线消息同步。
	FetchPrivate(ctx context.Context, userID string, limit int) ([]StoredMessage, error)
}

// GORMMessageStore 基于 GORM 的默认实现。
type GORMMessageStore struct {
	db *gorm.DB
}

// NewGORMMessageStore 创建默认存储。模型需通过 orm.DB.AutoMigrate 登记。
func NewGORMMessageStore(db *gorm.DB) *GORMMessageStore {
	return &GORMMessageStore{db: db}
}

// Save 落库。
func (s *GORMMessageStore) Save(ctx context.Context, msg *StoredMessage) error {
	return s.db.WithContext(ctx).Create(msg).Error
}

// Fetch 拉取历史：先按 id 降序取最近 limit 条，再翻转为升序返回。
func (s *GORMMessageStore) Fetch(ctx context.Context, room, sinceID string, limit int) ([]StoredMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	q := s.db.WithContext(ctx).Where("room = ?", room)
	if sinceID != "" {
		q = q.Where("id > ?", sinceID)
	}
	var out []StoredMessage
	if err := q.Order("id DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// FetchPrivate 私聊离线同步：与 userID 相关（发送或接收）的最近消息，升序。
func (s *GORMMessageStore) FetchPrivate(ctx context.Context, userID string, limit int) ([]StoredMessage, error) {
	if limit <= 0 {
		limit = 50
	}
	var out []StoredMessage
	q := s.db.WithContext(ctx).
		Where("room LIKE ?", "p:%").
		Where("sender = ? OR recipient = ?", userID, userID).
		Order("id DESC").Limit(limit)
	if err := q.Find(&out).Error; err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
