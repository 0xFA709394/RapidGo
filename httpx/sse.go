package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
)

// SSEvent 是一条 Server-Sent Event。字符串和 []byte Data 原样发送，其他类型 JSON 编码。
type SSEvent struct {
	ID    string
	Event string
	Data  any
	Retry time.Duration
}

// SSE 是已建立的服务端事件流，不可在多个 goroutine 中并发写入。
type SSE struct {
	writer       http.ResponseWriter
	controller   *http.ResponseController
	ctx          context.Context
	writeTimeout time.Duration
}

// SSE 设置事件流响应头、发送 200 并刷新首包。ResponseWriter 不支持 Flush 时返回错误。
func (c *Ctx) SSE() (*SSE, error) {
	_, hasFlushError := c.W.(interface{ FlushError() error })
	_, hasFlusher := c.W.(http.Flusher)
	if !hasFlushError && !hasFlusher {
		return nil, errorsx.New(errorsx.CodeInternal, "streaming unsupported")
	}
	controller := http.NewResponseController(c.W)
	header := c.W.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	c.W.WriteHeader(http.StatusOK)
	c.wrote = true
	if err := controller.Flush(); err != nil {
		return nil, errorsx.Wrap(err, errorsx.CodeInternal, "streaming unsupported")
	}
	return &SSE{writer: c.W, controller: controller, ctx: c.R.Context()}, nil
}

// SetWriteTimeout 设置每次写入允许的最长时间；Send、Comment 和 Retry 会自动续期。
// d=0 清除写截止时间，负数返回错误。ResponseWriter 不支持截止时间时返回错误。
func (s *SSE) SetWriteTimeout(d time.Duration) error {
	if d < 0 {
		return errors.New("httpx: SSE write timeout must not be negative")
	}
	var deadline time.Time
	if d > 0 {
		deadline = time.Now().Add(d)
	}
	if err := s.controller.SetWriteDeadline(deadline); err != nil {
		return err
	}
	s.writeTimeout = d
	return nil
}

func (s *SSE) renewWriteDeadline() error {
	if s.writeTimeout <= 0 {
		return nil
	}
	return s.controller.SetWriteDeadline(time.Now().Add(s.writeTimeout))
}

// Send 写入一条完整事件并立即 Flush，支持多行 Data、Last-Event-ID 和重连 retry。
func (s *SSE) Send(event SSEvent) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if strings.ContainsAny(event.ID, "\r\n") || strings.ContainsAny(event.Event, "\r\n") || event.Retry < 0 {
		return errors.New("httpx: invalid SSE event")
	}
	var data []byte
	switch value := event.Data.(type) {
	case string:
		data = []byte(value)
	case []byte:
		data = value
	default:
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			return fmt.Errorf("httpx: encode SSE data: %w", err)
		}
		data = encoded
	}
	var buffer bytes.Buffer
	if event.ID != "" {
		fmt.Fprintf(&buffer, "id: %s\n", event.ID)
	}
	if event.Event != "" {
		fmt.Fprintf(&buffer, "event: %s\n", event.Event)
	}
	if event.Retry > 0 {
		fmt.Fprintf(&buffer, "retry: %d\n", event.Retry.Milliseconds())
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		fmt.Fprintf(&buffer, "data: %s\n", line)
	}
	buffer.WriteString("\n")
	if err := s.renewWriteDeadline(); err != nil {
		return err
	}
	if _, err := s.writer.Write(buffer.Bytes()); err != nil {
		return err
	}
	return s.controller.Flush()
}

// Comment 发送 SSE 注释，可用于代理心跳和防止连接空闲关闭。
func (s *SSE) Comment(text string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if strings.ContainsAny(text, "\r\n") {
		return errors.New("httpx: invalid SSE comment")
	}
	if err := s.renewWriteDeadline(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.writer, ": %s\n\n", text); err != nil {
		return err
	}
	return s.controller.Flush()
}

// Retry 单独设置客户端重连间隔，单位毫秒。
func (s *SSE) Retry(interval time.Duration) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if interval <= 0 {
		return errors.New("httpx: SSE retry must be positive")
	}
	if err := s.renewWriteDeadline(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.writer, "retry: %s\n\n", strconv.FormatInt(interval.Milliseconds(), 10)); err != nil {
		return err
	}
	return s.controller.Flush()
}
