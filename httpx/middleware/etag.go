package middleware

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/rapidgo/rapidgo/httpx"
)

// ETag 为 GET/HEAD 的 2xx 小响应生成强 ETag，并在 If-None-Match 命中时返回 304。
// maxBufferedBytes<=0 默认 1 MiB；超过缓冲、提前 Flush 或 Hijack 时直接流式写出。
func ETag(maxBufferedBytes int) httpx.Middleware {
	if maxBufferedBytes <= 0 {
		maxBufferedBytes = 1 << 20
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				next.ServeHTTP(w, r)
				return
			}
			writer := &etagWriter{ResponseWriter: w, maximum: maxBufferedBytes, ifNoneMatch: r.Header.Get("If-None-Match")}
			defer writer.close()
			next.ServeHTTP(writer, r)
		})
	}
}

type etagWriter struct {
	http.ResponseWriter
	maximum     int
	ifNoneMatch string
	status      int
	body        bytes.Buffer
	streaming   bool
	hijacked    bool
}

func (w *etagWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *etagWriter) Write(data []byte) (int, error) {
	if w.hijacked {
		return 0, errors.New("middleware: connection hijacked")
	}
	if !w.streaming && w.body.Len()+len(data) > w.maximum {
		w.streaming = true
		w.writeHeader()
		if w.body.Len() > 0 {
			if _, err := w.ResponseWriter.Write(w.body.Bytes()); err != nil {
				return 0, err
			}
			w.body.Reset()
		}
	}
	if w.streaming {
		return w.ResponseWriter.Write(data)
	}
	w.body.Write(data)
	return len(data), nil
}

func (w *etagWriter) FlushError() error {
	if !w.streaming {
		w.streaming = true
		w.writeHeader()
		if w.body.Len() > 0 {
			if _, err := w.ResponseWriter.Write(w.body.Bytes()); err != nil {
				return err
			}
			w.body.Reset()
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *etagWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("middleware: underlying writer is not a Hijacker")
	}
	return hijacker.Hijack()
}

func (w *etagWriter) close() {
	if w.hijacked || w.streaming {
		return
	}
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	etag := w.Header().Get("ETag")
	if etag == "" && status >= 200 && status < 300 && status != http.StatusNoContent {
		digest := sha256.Sum256(w.body.Bytes())
		etag = `"` + hex.EncodeToString(digest[:]) + `"`
		w.Header().Set("ETag", etag)
	}
	if status >= 200 && status < 300 && status != http.StatusNoContent && etag != "" && etagMatches(w.ifNoneMatch, etag) {
		w.Header().Del("Content-Length")
		w.ResponseWriter.WriteHeader(http.StatusNotModified)
		return
	}
	w.ResponseWriter.WriteHeader(status)
	if w.body.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.body.Bytes())
	}
}

func (w *etagWriter) writeHeader() {
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(status)
}

func etagMatches(header, etag string) bool {
	etag = strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}
