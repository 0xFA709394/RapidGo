// Package sms 提供短信发送的统一抽象：消息模型、手机号规范化、内存发送器
// （开发/测试）、通用 Webhook 网关，以及阿里云/腾讯云短信直连实现。
package sms

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrInvalidPhone 表示手机号无法规范化为 E.164。
	ErrInvalidPhone = errors.New("sms: invalid phone number")
	// ErrInvalidMessage 表示消息缺少模板、内容或签名等必要信息。
	ErrInvalidMessage = errors.New("sms: invalid message")
)

// Message 是一条短信。模板短信使用 Template + Params，自由文本使用 Content；
// 两者同时存在时以模板短信为准，Content 可作为网关降级内容。
type Message struct {
	To             string            `json:"to"`
	SignName       string            `json:"sign_name,omitempty"`
	Template       string            `json:"template,omitempty"`
	Params         map[string]string `json:"params,omitempty"`
	TemplateParams []string          `json:"template_params,omitempty"` // 有序模板参数（腾讯云等）
	Content        string            `json:"content,omitempty"`
	RequestID      string            `json:"request_id,omitempty"`
}

// Result 是发送结果。
type Result struct {
	MessageID string
	RequestID string
	Provider  string
}

// Sender 发送短信。实现必须尊重 ctx 取消，并对可重试错误自行决定重试策略。
type Sender interface {
	Send(ctx context.Context, msg Message) (Result, error)
}

// ProviderError 表示短信服务商明确返回的业务错误。
type ProviderError struct {
	Provider string
	Code     string
	Message  string
	Status   int
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "sms: provider error"
	}
	if e.Code != "" {
		return fmt.Sprintf("sms: %s error %s: %s", e.Provider, e.Code, e.Message)
	}
	return fmt.Sprintf("sms: %s error: %s", e.Provider, e.Message)
}

// NormalizePhone 将常见手机号写法规范化为 E.164。
//
//   - 去除空格、连字符、括号和点；
//   - 接受 +8613800138000、8613800138000、008613800138000；
//   - 中国大陆 11 位手机号自动补 +86；
//   - 其他 7-15 位纯数字按 E.164 处理并补 +。
func NormalizePhone(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ErrInvalidPhone
	}
	var digits strings.Builder
	plus := false
	for i, r := range s {
		switch {
		case r == '+' && i == 0:
			plus = true
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case unicode.IsSpace(r), r == '-', r == '(', r == ')', r == '.':
			continue
		default:
			return "", fmt.Errorf("%w: unexpected character %q", ErrInvalidPhone, r)
		}
	}
	d := digits.String()
	if d == "" {
		return "", ErrInvalidPhone
	}
	if strings.HasPrefix(d, "00") {
		d = d[2:]
		plus = true
	}
	if plus {
		if len(d) < 7 || len(d) > 15 {
			return "", fmt.Errorf("%w: length %d", ErrInvalidPhone, len(d))
		}
		return "+" + d, nil
	}
	if len(d) == 11 && d[0] == '1' {
		return "+86" + d, nil
	}
	if len(d) >= 7 && len(d) <= 15 {
		return "+" + d, nil
	}
	return "", fmt.Errorf("%w: length %d", ErrInvalidPhone, len(d))
}

// MaskPhone 返回脱敏手机号，便于日志与审计展示。
// 中国大陆号码输出 138****8000，其他号码保留前 3 位与后 4 位。
func MaskPhone(phone string) string {
	p, err := NormalizePhone(phone)
	if err != nil {
		return ""
	}
	d := strings.TrimPrefix(p, "+")
	if strings.HasPrefix(p, "+86") && len(d) == 13 {
		d = d[2:]
		return d[:3] + "****" + d[len(d)-4:]
	}
	if len(d) <= 7 {
		return "****"
	}
	return "+" + d[:3] + "****" + d[len(d)-4:]
}

// prepareMessage 校验并规范化消息，同时应用发送器级默认签名/模板。
func prepareMessage(msg Message, defaultSign, defaultTemplate string) (Message, error) {
	phone, err := NormalizePhone(msg.To)
	if err != nil {
		return Message{}, err
	}
	msg.To = phone
	if strings.TrimSpace(msg.SignName) == "" {
		msg.SignName = defaultSign
	}
	if strings.TrimSpace(msg.Template) == "" {
		msg.Template = defaultTemplate
	}
	msg.SignName = strings.TrimSpace(msg.SignName)
	msg.Template = strings.TrimSpace(msg.Template)
	msg.Content = strings.TrimSpace(msg.Content)
	msg.RequestID = strings.TrimSpace(msg.RequestID)
	if msg.Template == "" && msg.Content == "" {
		return Message{}, fmt.Errorf("%w: template or content required", ErrInvalidMessage)
	}
	if utf8.RuneCountInString(msg.Content) > 500 {
		return Message{}, fmt.Errorf("%w: content exceeds 500 characters", ErrInvalidMessage)
	}
	if len(msg.Params) > 0 {
		params := make(map[string]string, len(msg.Params))
		for k, v := range msg.Params {
			if strings.TrimSpace(k) == "" {
				return Message{}, fmt.Errorf("%w: empty param key", ErrInvalidMessage)
			}
			params[k] = v
		}
		msg.Params = params
	}
	return msg, nil
}
