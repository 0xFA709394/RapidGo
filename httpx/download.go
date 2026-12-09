package httpx

import (
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
)

// DownloadOptions 配置通用附件下载。ContentType 为空时按文件名扩展名或内容检测；
// ModTime 非零时支持 If-Modified-Since 等条件请求。
type DownloadOptions struct {
	Filename    string
	ContentType string
	ModTime     time.Time
}

// Download 以附件形式流式返回内容，支持 Range、HEAD 和标准条件请求。
// content 由调用方关闭；响应开始后发生的读取或写入错误不能再替换为 JSON 错误页。
func (c *Ctx) Download(opts DownloadOptions, content io.ReadSeeker) error {
	if opts.Filename == "" || strings.ContainsAny(opts.Filename, "\r\n\x00/\\") {
		return errorsx.New(errorsx.CodeBadRequest, "invalid download filename")
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": opts.Filename})
	if disposition == "" {
		return errorsx.New(errorsx.CodeBadRequest, "invalid download filename")
	}
	if content == nil {
		return errorsx.New(errorsx.CodeBadRequest, "download content required")
	}
	if opts.ContentType != "" {
		if _, _, err := mime.ParseMediaType(opts.ContentType); err != nil {
			return errorsx.Wrap(err, errorsx.CodeBadRequest, "invalid download Content-Type")
		}
		c.W.Header().Set("Content-Type", opts.ContentType)
	}
	header := c.W.Header()
	header.Set("Content-Disposition", disposition)
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	c.wrote = true
	http.ServeContent(c.W, c.R, opts.Filename, opts.ModTime, content)
	return nil
}
