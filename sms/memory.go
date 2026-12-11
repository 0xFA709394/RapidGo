package sms

import (
	"context"
	"sync"

	"github.com/rapidgo/rapidgo/uuid"
)

// MemorySender 把短信保存在内存中，适合本地开发、单元测试和消息断言。
// 生产环境请使用 WebhookSender 或 AliyunSender。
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
	prepared, err := prepareMessage(msg, "", "")
	if err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return Result{}, s.fail
	}
	s.msgs = append(s.msgs, cloneMessage(prepared))
	return Result{MessageID: uuid.NewString(), Provider: "memory", RequestID: prepared.RequestID}, nil
}

// Fail 让后续 Send 返回指定错误；传 nil 恢复正常。用于测试失败分支。
func (s *MemorySender) Fail(err error) {
	s.mu.Lock()
	s.fail = err
	s.mu.Unlock()
}

// Messages 返回已记录消息的副本。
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
	if msg.TemplateParams != nil {
		msg.TemplateParams = append([]string(nil), msg.TemplateParams...)
	}
	if msg.Params != nil {
		params := make(map[string]string, len(msg.Params))
		for k, v := range msg.Params {
			params[k] = v
		}
		msg.Params = params
	}
	return msg
}
