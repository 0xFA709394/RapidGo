package middleware

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/idempotency"
)

const idempotencyKeyHeader = "Idempotency-Key"

// IdempotencyOptions 控制 HTTP 幂等请求的锁、结果保留和等待行为。零值使用默认值。
type IdempotencyOptions struct {
	TTL          time.Duration
	LockTTL      time.Duration
	WaitInterval time.Duration
	Required     bool
	MaxKeyLength int
}

// Idempotency 防止携带相同 Idempotency-Key 的重复请求重复执行业务。
// 并发相同请求等待首个请求完成后重放其响应；5xx 不缓存。多实例部署必须使用共享 Store。
func Idempotency(store idempotency.Store, opts IdempotencyOptions) httpx.Middleware {
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	if opts.LockTTL <= 0 {
		opts.LockTTL = 2 * time.Minute
	}
	if opts.WaitInterval <= 0 {
		opts.WaitInterval = 10 * time.Millisecond
	}
	if opts.MaxKeyLength <= 0 {
		opts.MaxKeyLength = 255
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get(idempotencyKeyHeader)
			if key == "" && !opts.Required {
				next.ServeHTTP(w, r)
				return
			}
			if key == "" {
				writeIdempotencyError(w, errorsx.New(errorsx.CodeBadRequest, "missing Idempotency-Key"))
				return
			}
			if len(key) > opts.MaxKeyLength {
				writeIdempotencyError(w, errorsx.New(errorsx.CodeBadRequest, "Idempotency-Key too long"))
				return
			}
			if store == nil {
				writeIdempotencyError(w, errorsx.New(errorsx.CodeCache, "idempotency store unavailable"))
				return
			}

			body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20+1))
			if err != nil {
				writeIdempotencyError(w, errorsx.New(errorsx.CodeBadRequest, "read request body failed"))
				return
			}
			if len(body) > 8<<20 {
				_ = httpx.WriteEnvelope(w, http.StatusRequestEntityTooLarge, errorsx.CodeBadRequest, "request body too large", nil, nil)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))

			fingerprintInput := append([]byte(r.URL.RawQuery+"\x00"), body...)
			fingerprintHash := sha256.Sum256(fingerprintInput)
			fingerprint := hex.EncodeToString(fingerprintHash[:])
			principal, _ := auth.PrincipalFrom(r.Context())
			if principal.UserID == "" {
				principal.UserID = "anonymous"
			}
			keyHash := sha256.Sum256([]byte(principal.UserID + "\x00" + r.Method + "\x00" + r.URL.Path + "\x00" + key))
			storageKey := "rapidgo:idempotency:" + hex.EncodeToString(keyHash[:])
			token := uuid.NewString()

			claimed, err := store.Claim(r.Context(), storageKey, token, fingerprint, opts.LockTTL)
			for err == nil && !claimed {
				if response, ok, loadErr := store.Load(r.Context(), storageKey); loadErr != nil {
					err = loadErr
					break
				} else if ok {
					writeStoredResponse(w, response, true)
					return
				}
				select {
				case <-r.Context().Done():
					return
				case <-time.After(opts.WaitInterval):
				}
				claimed, err = store.Claim(r.Context(), storageKey, token, fingerprint, opts.LockTTL)
			}
			if err != nil {
				if errors.Is(err, idempotency.ErrConflict) {
					writeIdempotencyError(w, errorsx.New(errorsx.CodeConflict, "Idempotency-Key already used with different request"))
					return
				}
				writeIdempotencyError(w, errorsx.Wrap(err, errorsx.CodeCache, "idempotency store error"))
				return
			}

			capture := newCaptureResponseWriter()
			completed := false
			defer func() {
				if !completed {
					_ = store.Release(r.Context(), storageKey, token)
				}
			}()
			next.ServeHTTP(capture, r)
			response := capture.response()
			if response.Status >= http.StatusInternalServerError {
				writeStoredResponse(w, response, false)
				return
			}
			stored, err := store.Complete(r.Context(), storageKey, token, response, opts.TTL)
			if err != nil {
				writeIdempotencyError(w, errorsx.Wrap(err, errorsx.CodeCache, "idempotency store error"))
				return
			}
			if !stored {
				writeIdempotencyError(w, errorsx.New(errorsx.CodeConflict, "idempotency request ownership expired"))
				return
			}
			completed = true
			writeStoredResponse(w, response, false)
		})
	}
}

type captureResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newCaptureResponseWriter() *captureResponseWriter {
	return &captureResponseWriter{header: make(http.Header)}
}

func (w *captureResponseWriter) Header() http.Header { return w.header }

func (w *captureResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *captureResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(data)
}

func (w *captureResponseWriter) response() idempotency.Response {
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	return idempotency.Response{Status: status, Header: w.header.Clone(), Body: append([]byte(nil), w.body.Bytes()...)}
}

func writeStoredResponse(w http.ResponseWriter, response idempotency.Response, replayed bool) {
	for key, values := range response.Header {
		w.Header()[key] = append([]string(nil), values...)
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.WriteHeader(response.Status)
	_, _ = w.Write(response.Body)
}

func writeIdempotencyError(w http.ResponseWriter, err error) {
	e := errorsx.From(err)
	_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
}
