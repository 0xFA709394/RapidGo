package httpx

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
)

// StreamOptions 配置不可寻址内容流。Filename 为空时不设置 Content-Disposition；
// ContentLength>0 时设置响应长度，ContentType 为空时使用 application/octet-stream。
type StreamOptions struct {
	Filename      string
	ContentType   string
	ContentLength int64
}

// Stream 将 io.Reader 内容写入响应，适合 S3 等只提供顺序读取的对象流。
// 调用方负责关闭 content；响应开始后的读取/写入错误只记录，不再追加 JSON 错误页。
func (c *Ctx) Stream(opts StreamOptions, content io.Reader) error {
	if content == nil {
		return errorsx.New(errorsx.CodeBadRequest, "stream content required")
	}
	if opts.ContentLength < 0 {
		return errorsx.New(errorsx.CodeBadRequest, "invalid stream content length")
	}
	contentType := opts.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid stream Content-Type")
	}
	disposition := ""
	if opts.Filename != "" {
		if strings.ContainsAny(opts.Filename, "\r\n\x00/\\") {
			return errorsx.New(errorsx.CodeBadRequest, "invalid stream filename")
		}
		disposition = mime.FormatMediaType("attachment", map[string]string{"filename": opts.Filename})
		if disposition == "" {
			return errorsx.New(errorsx.CodeBadRequest, "invalid stream filename")
		}
	}
	header := c.W.Header()
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	if opts.ContentLength > 0 {
		header.Set("Content-Length", strconv.FormatInt(opts.ContentLength, 10))
	}
	if disposition != "" {
		header.Set("Content-Disposition", disposition)
	}
	c.W.WriteHeader(http.StatusOK)
	c.wrote = true
	_, err := io.Copy(c.W, content)
	return err
}
