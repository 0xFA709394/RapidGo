package httpx

import (
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/errorsx"
)

// UploadOptions 配置文件大小、MIME 和扩展名白名单。白名单为空表示不限制对应类型。
type UploadOptions struct {
	MaxBytes          int64
	AllowedTypes      []string
	AllowedExtensions []string
}

// UploadResult 描述安全保存的上传文件。
type UploadResult struct {
	SavedName    string
	OriginalName string
	Size         int64
	ContentType  string
}

// SaveUploadWithOptions 校验 MIME 魔数、扩展名和实际写入大小，并清理失败或超限文件。
func (c *Ctx) SaveUploadWithOptions(name, dir string, opts UploadOptions) (result UploadResult, err error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 32 << 20
	}
	c.R.Body = http.MaxBytesReader(c.W, c.R.Body, opts.MaxBytes+1<<20)
	file, header, err := c.FormFile(name)
	if err != nil {
		return result, err
	}
	defer file.Close()
	if header.Size > opts.MaxBytes {
		return result, errorsx.New(errorsx.CodePayloadTooLarge, "file too large")
	}
	result.OriginalName = filepath.Base(header.Filename)
	extension := sanitizeUploadExtension(filepath.Ext(result.OriginalName))
	if !allowedUploadExtension(extension, opts.AllowedExtensions) {
		return result, errorsx.New(errorsx.CodeValidation, "file extension not allowed")
	}

	prefix := make([]byte, 512)
	n, readErr := io.ReadFull(file, prefix)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return result, errorsx.Wrap(readErr, errorsx.CodeBadRequest, "read upload failed")
	}
	prefix = prefix[:n]
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return result, errorsx.Wrap(err, errorsx.CodeBadRequest, "rewind upload failed")
	}
	result.ContentType = http.DetectContentType(prefix)
	if mediaType, _, err := mime.ParseMediaType(result.ContentType); err == nil {
		result.ContentType = mediaType
	}
	if !allowedUploadType(result.ContentType, opts.AllowedTypes) {
		return result, errorsx.New(errorsx.CodeValidation, "file content type not allowed")
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return result, errorsx.Wrap(err, errorsx.CodeInternal, "mkdir failed")
	}
	result.SavedName = uuid.NewString() + extension
	output, err := os.Create(filepath.Join(dir, result.SavedName))
	if err != nil {
		return result, errorsx.Wrap(err, errorsx.CodeInternal, "create file failed")
	}
	defer func() {
		_ = output.Close()
		if err != nil {
			_ = os.Remove(filepath.Join(dir, result.SavedName))
		}
	}()
	written, err := io.Copy(output, io.LimitReader(file, opts.MaxBytes+1))
	if err != nil {
		return result, errorsx.Wrap(err, errorsx.CodeInternal, "write file failed")
	}
	if written > opts.MaxBytes {
		return result, errorsx.New(errorsx.CodePayloadTooLarge, "file too large")
	}
	result.Size = written
	if err := output.Close(); err != nil {
		return result, errorsx.Wrap(err, errorsx.CodeInternal, "close file failed")
	}
	return result, nil
}

func sanitizeUploadExtension(extension string) string {
	extension = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' {
			return r
		}
		return -1
	}, extension)
	return strings.ToLower(extension)
}

func allowedUploadExtension(extension string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		if extension == item {
			return true
		}
	}
	return false
}

func allowedUploadType(contentType string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		item = strings.TrimSpace(item)
		if mediaType, _, err := mime.ParseMediaType(item); err == nil {
			item = mediaType
		}
		if contentType == item {
			return true
		}
	}
	return false
}
