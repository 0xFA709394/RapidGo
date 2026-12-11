package middleware

import (
	"bufio"
	"context"
	"errors"
	"github.com/rapidgo/rapidgo/metrics"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/ratelimit"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Timeout 为请求设置超时；超时且尚未写响应时返回 504 统一错误格式。
// 语义为「首写生效」：下游处理器与超时兜底谁先写响应谁生效，后写方被抑制。
func Timeout(d time.Duration) httpx.Middleware {
	if d <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()

			tw := newTimeoutWriter(w)
			done := make(chan struct{})
			go func() {
				defer func() {
					if rec := recover(); rec != nil {
						tw.mu.Lock()
						tw.panicked = rec
						tw.mu.Unlock()
					}
					close(done)
				}()
				next.ServeHTTP(tw, r.WithContext(ctx))
			}()

			select {
			case <-done:
				tw.mu.Lock()
				p := tw.panicked
				tw.mu.Unlock()
				if p != nil {
					// 处理器在 goroutine 中 panic，转回请求 goroutine
					// 交由外层 Recovery 统一处理。
					panic(p)
				}
				return
			case <-ctx.Done():
				tw.mu.Lock()
				defer tw.mu.Unlock()
				if tw.wroteByHandler || tw.hijacked {
					return // 处理器已写出响应或已接管连接（如 WebSocket），兜底让位
				}
				tw.timedOut = true // 抑制处理器后续写出
				_ = httpx.WriteEnvelope(w, http.StatusGatewayTimeout,
					errorsx.CodeTimeout, "request timeout", nil, nil)
			}
		})
	}
}

// timeoutWriter 在超时兜底接管后抑制下游写出的 ResponseWriter。
//
// 竞态安全设计：Header() 返回私有 header map（仅处理器 goroutine 触碰），
// 只有处理器在锁内真正胜出时才合并到底层响应；超时兜底则直接写底层，
// 双方对底层 writer 的访问均持有 tw.mu，互斥安全。
type timeoutWriter struct {
	w http.ResponseWriter

	mu             sync.Mutex
	timedOut       bool        // 超时兜底已接管
	wroteByHandler bool        // 处理器已开始写出
	hijacked       bool        // 处理器已 Hijack 接管连接（WebSocket 升级后）
	hdr            http.Header // 处理器设置的响应头（私有）
	panicked       any
}

func newTimeoutWriter(w http.ResponseWriter) *timeoutWriter {
	return &timeoutWriter{w: w, hdr: make(http.Header)}
}

func (tw *timeoutWriter) Header() http.Header { return tw.hdr }

// mergeHeaders 将私有 header 合并到底层响应（须持有 tw.mu）。
func (tw *timeoutWriter) mergeHeaders(dst http.Header) {
	for k, vv := range tw.hdr {
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func (tw *timeoutWriter) WriteHeader(code int) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return
	}
	tw.wroteByHandler = true
	tw.mergeHeaders(tw.w.Header())
	tw.w.WriteHeader(code)
}

func (tw *timeoutWriter) Write(b []byte) (int, error) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return 0, nil
	}
	if !tw.wroteByHandler {
		// 未显式 WriteHeader 的首次写 body：先同步 header
		tw.wroteByHandler = true
		tw.mergeHeaders(tw.w.Header())
	}
	return tw.w.Write(b)
}

// FlushError 转发流式响应刷新（SSE 等），并应用首写生效语义。
func (tw *timeoutWriter) FlushError() error {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	if tw.timedOut {
		return nil
	}
	if !tw.wroteByHandler {
		tw.wroteByHandler = true
		tw.mergeHeaders(tw.w.Header())
	}
	return http.NewResponseController(tw.w).Flush()
}

// Hijack 转发 http.Hijacker（WebSocket 等协议升级需要）。
// 接管后超时兜底不再触碰该连接。
func (tw *timeoutWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	tw.mu.Lock()
	tw.hijacked = true
	tw.mu.Unlock()
	h, ok := tw.w.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("middleware: underlying writer is not a Hijacker")
	}
	return h.Hijack()
}

// RateLimit 全局限流（令牌桶），超限返回 42900。
func RateLimit(r ratelimit.Limit, burst int) httpx.Middleware {
	return RateLimitWithMetrics(r, burst, nil)
}

// RateLimitWithMetrics 与 RateLimit 相同，并记录 scope=local 的拒绝次数。
func RateLimitWithMetrics(r ratelimit.Limit, burst int, m *metrics.Metrics) httpx.Middleware {
	lim := ratelimit.NewLimiter(r, burst)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !lim.Allow() {
				m.RecordRateLimitRejection("local", "limit")
				_ = httpx.WriteEnvelope(w, http.StatusTooManyRequests,
					errorsx.CodeTooManyRequests, "too many requests", nil, nil)
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}
