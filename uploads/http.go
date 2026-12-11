package uploads

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/storage"
)

// Register 在 router 上挂载分片上传端点：
//
//	POST   {prefix}
//	GET    {prefix}/{id}
//	PUT    {prefix}/{id}/chunks/{index}
//	POST   {prefix}/{id}/complete
//	DELETE {prefix}/{id}
//
// 认证/授权应由调用方通过全局或分组中间件提供。
func (m *Manager) Register(router *httpx.Router, prefix string) error {
	if router == nil {
		return errors.New("uploads: router required")
	}
	if m == nil {
		return errors.New("uploads: manager required")
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "/uploads"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return errors.New("uploads: invalid prefix")
	}
	for _, route := range router.Routes() {
		if route.Pattern == prefix || strings.HasPrefix(route.Pattern, prefix+"/") {
			return fmt.Errorf("uploads: route %s already registered", route.Pattern)
		}
	}
	group := router.Group(prefix)
	group.POST("", m.create)
	group.GET("/{id}", m.status)
	group.PUT("/{id}/chunks/{index}", m.uploadChunk)
	group.POST("/{id}/complete", m.complete)
	group.DELETE("/{id}", m.abort)
	return nil
}

func (m *Manager) create(c *httpx.Ctx) error {
	var req CreateRequest
	if err := c.BindWithOptions(&req, httpx.BindOptions{MaxBodyBytes: 1 << 20}); err != nil {
		return err
	}
	view, err := m.Create(c.R.Context(), req)
	if err != nil {
		return uploadError(err)
	}
	return c.Created("", view)
}

func (m *Manager) status(c *httpx.Ctx) error {
	view, err := m.Status(c.R.Context(), c.Param("id"))
	if err != nil {
		return uploadError(err)
	}
	return c.OK(view)
}

func (m *Manager) uploadChunk(c *httpx.Ctx) error {
	index, err := strconv.Atoi(c.Param("index"))
	if err != nil || index < 0 {
		return errorsx.New(errorsx.CodeBadRequest, "invalid chunk index")
	}
	c.W.Header().Set("Cache-Control", "no-store")
	view, err := m.UploadChunk(c.R.Context(), c.Param("id"), index, c.R.Body)
	if err != nil {
		return uploadError(err)
	}
	return c.OK(view)
}

func (m *Manager) complete(c *httpx.Ctx) error {
	object, err := m.Complete(c.R.Context(), c.Param("id"))
	if err != nil {
		return uploadError(err)
	}
	return c.OK(object)
}

func (m *Manager) abort(c *httpx.Ctx) error {
	if err := m.Abort(c.R.Context(), c.Param("id")); err != nil {
		return uploadError(err)
	}
	return c.NoContent()
}

func uploadError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return errorsx.New(errorsx.CodeNotFound, "upload session not found")
	case errors.Is(err, ErrExpired):
		return errorsx.New(errorsx.CodeGone, "upload session expired")
	case errors.Is(err, ErrIncomplete):
		return errorsx.New(errorsx.CodeConflict, "upload incomplete")
	case errors.Is(err, ErrChunkSize), errors.Is(err, ErrChecksum),
		errors.Is(err, ErrInvalidChunk), errors.Is(err, ErrInvalidRequest):
		return errorsx.Wrap(err, errorsx.CodeValidation, "invalid upload")
	case errors.Is(err, ErrTooLarge):
		return errorsx.Wrap(err, errorsx.CodeBadRequest, "file too large")
	case errors.Is(err, storage.ErrSizeMismatch), errors.Is(err, storage.ErrTooLarge):
		return errorsx.Wrap(err, errorsx.CodeBadRequest, "storage rejected file")
	default:
		return errorsx.Wrap(err, errorsx.CodeInternal, "upload failed")
	}
}
