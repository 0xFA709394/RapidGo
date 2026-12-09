package middleware

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/rapidgo/rapidgo/httpx"
)

// CompressionOptions 配置 gzip 压缩。MinSize 默认 1024 字节，Level 默认 gzip.DefaultCompression。
type CompressionOptions struct {
	MinSize int
	Level   int
}

// Compress 按 Accept-Encoding 压缩文本响应。小响应、不可压缩类型、SSE 和 WebSocket 不压缩。
func Compress(opts CompressionOptions) httpx.Middleware {
	if opts.MinSize <= 0 {
		opts.MinSize = 1024
	}
	if opts.Level == 0 {
		opts.Level = gzip.DefaultCompression
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			addVary(w.Header(), "Accept-Encoding")
			if !acceptsGzip(r.Header.Get("Accept-Encoding")) || r.Header.Get("Upgrade") != "" {
				next.ServeHTTP(w, r)
				return
			}
			writer := &compressionWriter{ResponseWriter: w, minSize: opts.MinSize, level: opts.Level}
			defer writer.close()
			next.ServeHTTP(writer, r)
		})
	}
}

type compressionWriter struct {
	http.ResponseWriter
	minSize  int
	level    int
	status   int
	buffer   bytes.Buffer
	out      io.Writer
	gzip     *gzip.Writer
	decided  bool
	hijacked bool
}

func (w *compressionWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
}

func (w *compressionWriter) Write(data []byte) (int, error) {
	if w.hijacked {
		return 0, errors.New("middleware: connection hijacked")
	}
	if w.decided {
		return w.out.Write(data)
	}
	if w.buffer.Len()+len(data) < w.minSize {
		w.buffer.Write(data)
		return len(data), nil
	}
	w.buffer.Write(data)
	if err := w.start(false); err != nil {
		return 0, err
	}
	if _, err := w.out.Write(w.buffer.Bytes()); err != nil {
		return 0, err
	}
	w.buffer.Reset()
	return len(data), nil
}

func (w *compressionWriter) FlushError() error {
	if !w.decided {
		if err := w.start(true); err != nil {
			return err
		}
	}
	if w.buffer.Len() > 0 {
		if _, err := w.out.Write(w.buffer.Bytes()); err != nil {
			return err
		}
		w.buffer.Reset()
	}
	if w.gzip != nil {
		if err := w.gzip.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *compressionWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("middleware: underlying writer is not a Hijacker")
	}
	return hijacker.Hijack()
}

func (w *compressionWriter) start(disableCompression bool) error {
	if w.decided {
		return nil
	}
	w.decided = true
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	if w.Header().Get("Content-Type") == "" && w.buffer.Len() > 0 {
		w.Header().Set("Content-Type", http.DetectContentType(w.buffer.Bytes()))
	}
	useGzip := !disableCompression && w.buffer.Len() >= w.minSize && w.buffer.Len() > 0 &&
		compressContentType(w.Header().Get("Content-Type")) && bodyAllowed(status) &&
		w.Header().Get("Content-Encoding") == ""
	w.out = w.ResponseWriter
	if useGzip {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Del("Content-Length")
		writer, err := gzip.NewWriterLevel(w.ResponseWriter, w.level)
		if err != nil {
			return err
		}
		w.gzip = writer
		w.out = writer
	}
	w.ResponseWriter.WriteHeader(status)
	return nil
}

func (w *compressionWriter) close() {
	if w.hijacked {
		return
	}
	if !w.decided {
		if err := w.start(true); err != nil {
			return
		}
	}
	if w.buffer.Len() > 0 {
		_, _ = w.out.Write(w.buffer.Bytes())
		w.buffer.Reset()
	}
	if w.gzip != nil {
		_ = w.gzip.Close()
	}
}

func compressContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json", "application/xml", "application/javascript", "application/wasm", "image/svg+xml":
		return true
	default:
		return strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
	}
}

func bodyAllowed(status int) bool {
	return status != http.StatusNoContent && status != http.StatusNotModified && status >= 200
}

func acceptsGzip(header string) bool {
	for _, item := range strings.Split(strings.ToLower(header), ",") {
		parts := strings.Split(strings.TrimSpace(item), ";")
		encoding := strings.TrimSpace(parts[0])
		if encoding != "gzip" && encoding != "*" {
			continue
		}
		allowed := true
		for _, parameter := range parts[1:] {
			key, value, ok := strings.Cut(strings.TrimSpace(parameter), "=")
			if ok && key == "q" {
				quality, err := strconv.ParseFloat(value, 64)
				if err != nil || quality <= 0 {
					allowed = false
				}
			}
		}
		if allowed {
			return true
		}
	}
	return false
}

func addVary(header http.Header, value string) {
	for _, existing := range header.Values("Vary") {
		for _, item := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(item), value) {
				return
			}
		}
	}
	header.Add("Vary", value)
}
