// Package push 提供推送通知抽象与 FCM HTTP v1 实现，支持单设备 token
// 与 topic 推送、通知/数据消息、高优先级与声音/角标配置。
package push

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/rapidgo/rapidgo/uuid"
)

var (
	// ErrInvalidMessage 表示消息缺少目标或内容非法。
	ErrInvalidMessage = errors.New("push: invalid message")
	// ErrInvalidConfig 表示服务账号或端点配置非法。
	ErrInvalidConfig = errors.New("push: invalid config")
	// ErrMessageTooLarge 表示序列化后的消息超过 FCM 4 KiB 限制。
	ErrMessageTooLarge = errors.New("push: message too large")
)

// Message 是一条推送消息。Token 与 Topic 二选一。
type Message struct {
	Token    string            `json:"token,omitempty"`
	Topic    string            `json:"topic,omitempty"`
	Title    string            `json:"title,omitempty"`
	Body     string            `json:"body,omitempty"`
	ImageURL string            `json:"image_url,omitempty"`
	Data     map[string]string `json:"data,omitempty"`
	Sound    string            `json:"sound,omitempty"`
	Badge    *int              `json:"badge,omitempty"`
	// HighPriority 对应 Android high priority 与 APNs 立即投递。
	HighPriority bool `json:"high_priority,omitempty"`
}

// Result 是推送结果。
type Result struct {
	MessageID string
	Provider  string
}

// Sender 是推送发送器。
type Sender interface {
	Send(ctx context.Context, msg Message) (Result, error)
}

// ProviderError 是推送服务商返回的错误。
type ProviderError struct {
	Provider string
	Status   int
	Code     string
	Message  string
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "push: provider error"
	}
	if e.Code != "" {
		return fmt.Sprintf("push: %s error %s (%d): %s", e.Provider, e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("push: %s error (%d): %s", e.Provider, e.Status, e.Message)
}

func normalizeMessage(msg Message) (Message, error) {
	msg.Token = strings.TrimSpace(msg.Token)
	msg.Topic = strings.TrimSpace(msg.Topic)
	if (msg.Token == "") == (msg.Topic == "") {
		return Message{}, fmt.Errorf("%w: exactly one of token or topic required", ErrInvalidMessage)
	}
	if len(msg.Token) > 4096 || len(msg.Topic) > 900 {
		return Message{}, fmt.Errorf("%w: target too long", ErrInvalidMessage)
	}
	if msg.Title == "" && msg.Body == "" && len(msg.Data) == 0 {
		return Message{}, fmt.Errorf("%w: title, body or data required", ErrInvalidMessage)
	}
	if len(msg.Data) > 0 {
		data := make(map[string]string, len(msg.Data))
		for key, value := range msg.Data {
			key = strings.TrimSpace(key)
			if key == "" {
				return Message{}, fmt.Errorf("%w: empty data key", ErrInvalidMessage)
			}
			data[key] = value
		}
		msg.Data = data
	}
	if msg.Badge != nil && *msg.Badge < 0 {
		return Message{}, fmt.Errorf("%w: badge must not be negative", ErrInvalidMessage)
	}
	return msg, nil
}

// MemorySender 把消息保存在内存中，适合开发与单元测试。
type MemorySender struct {
	mu   sync.Mutex
	msgs []Message
	fail error
}

// NewMemorySender 创建内存发送器。
func NewMemorySender() *MemorySender { return &MemorySender{} }

// Send 记录消息并返回随机消息 ID。
func (s *MemorySender) Send(ctx context.Context, msg Message) (Result, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}
	prepared, err := normalizeMessage(msg)
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return Result{}, s.fail
	}
	s.msgs = append(s.msgs, cloneMessage(prepared))
	return Result{MessageID: uuid.NewString(), Provider: "memory"}, nil
}

// Fail 让后续 Send 返回指定错误；传 nil 恢复。
func (s *MemorySender) Fail(err error) {
	s.mu.Lock()
	s.fail = err
	s.mu.Unlock()
}

// Messages 返回已记录消息的深拷贝。
func (s *MemorySender) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Message, len(s.msgs))
	for i, msg := range s.msgs {
		out[i] = cloneMessage(msg)
	}
	return out
}

// Last 返回最后一条消息。
func (s *MemorySender) Last() (Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.msgs) == 0 {
		return Message{}, false
	}
	return cloneMessage(s.msgs[len(s.msgs)-1]), true
}

func cloneMessage(msg Message) Message {
	if msg.Data != nil {
		data := make(map[string]string, len(msg.Data))
		for k, v := range msg.Data {
			data[k] = v
		}
		msg.Data = data
	}
	if msg.Badge != nil {
		badge := *msg.Badge
		msg.Badge = &badge
	}
	return msg
}
