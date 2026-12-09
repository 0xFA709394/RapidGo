package webhook

import (
	"bytes"
	"io"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Options 配置 Webhook HTTP 验签。TimestampHeader 为空时只校验请求体签名。
type Options struct {
	SignatureHeader string
	TimestampHeader string
	Tolerance       time.Duration
	MaxBodyBytes    int64
}

// HMAC 验证 Webhook 请求并恢复 Body，供后续 JSON Bind 使用。默认签名头为
// X-Webhook-Signature，正文上限 1 MiB，配置时间戳头后默认容忍窗口 5 分钟。
func HMAC(secret string, opts Options) httpx.Middleware {
	if opts.SignatureHeader == "" {
		opts.SignatureHeader = "X-Webhook-Signature"
	}
	if opts.MaxBodyBytes < 0 {
		opts.MaxBodyBytes = 0
	}
	if opts.MaxBodyBytes == 0 {
		opts.MaxBodyBytes = 1 << 20
	}
	if opts.Tolerance <= 0 {
		opts.Tolerance = 5 * time.Minute
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(io.LimitReader(r.Body, opts.MaxBodyBytes+1))
			if err != nil {
				writeWebhookError(w, http.StatusBadRequest, errorsx.CodeBadRequest, "read webhook body failed")
				return
			}
			if int64(len(body)) > opts.MaxBodyBytes {
				writeWebhookError(w, http.StatusRequestEntityTooLarge, errorsx.CodeBadRequest, "webhook body too large")
				return
			}
			signature := r.Header.Get(opts.SignatureHeader)
			if opts.TimestampHeader != "" {
				err = VerifyTimestamp(secret, r.Header.Get(opts.TimestampHeader), body, signature, opts.Tolerance)
			} else {
				err = Verify(secret, body, signature)
			}
			if err != nil {
				writeWebhookError(w, http.StatusUnauthorized, errorsx.CodeUnauthorized, "invalid webhook signature")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
		})
	}
}

func writeWebhookError(w http.ResponseWriter, status, code int, message string) {
	_ = httpx.WriteEnvelope(w, status, code, message, nil, nil)
}
