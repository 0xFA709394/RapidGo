// Package middleware 提供 httpx 框架级中间件：
// Recovery、RequestID、AccessLog、CORS、Timeout、RateLimit、JWT。
package middleware

import (
	"bufio"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"runtime"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/logx"
)

// statusWriter 捕获响应状态码与写出状态。
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
	bytes  int64
}

// Hijack 转发 http.Hijacker（WebSocket 等协议升级需要）。
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("middleware: underlying writer is not a Hijacker")
	}
	return h.Hijack()
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) FlushError() error {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Recovery 兜底 panic：记录堆栈并返回 500 统一错误格式。
func Recovery(log *slog.Logger) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			defer func() {
				if rec := recover(); rec != nil {
					buf := make([]byte, 8192)
					n := runtime.Stack(buf, false)
					logx.FromContext(r.Context()).Error("panic recovered",
						"method", r.Method, "path", r.URL.Path,
						"panic", rec, "stack", string(buf[:n]))
					if !sw.wrote {
						_ = httpx.WriteEnvelope(sw, http.StatusInternalServerError,
							errorsx.CodeInternal, "internal error", nil, nil)
					}
				}
			}()
			next.ServeHTTP(sw, r)
		})
	}
}
