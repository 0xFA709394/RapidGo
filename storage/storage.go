// Package storage 提供统一对象存储接口与安全的本地文件系统实现。
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	// ErrNotFound 表示对象不存在。
	ErrNotFound = errors.New("storage: object not found")
	// ErrInvalidKey 表示对象 key 为空、包含路径穿越或格式非法。
	ErrInvalidKey = errors.New("storage: invalid object key")
	// ErrTooLarge 表示对象超过配置的大小上限。
	ErrTooLarge = errors.New("storage: object too large")
	// ErrSizeMismatch 表示实际读取大小与调用方声明不一致。
	ErrSizeMismatch = errors.New("storage: object size mismatch")
	// ErrPublicURLUnsupported 表示存储驱动未配置公开访问地址。
	ErrPublicURLUnsupported = errors.New("storage: public URL unsupported")
)

// Object 描述已存储对象的元数据。
type Object struct {
	Key  string
	Size int64
}

// ObjectInfo 是对象列表项，包含大小和修改时间。
type ObjectInfo struct {
	Key     string
	Size    int64
	ModTime time.Time
}

// ListOptions 配置对象前缀列表。After 为上一页最后一个 Key，Limit 默认 50、最大 1000。
type ListOptions struct {
	Prefix string
	After  string
	Limit  int
}

// Lister 是可选的对象列表接口，本地存储已实现；其他驱动可按需扩展。
type Lister interface {
	List(ctx context.Context, opts ListOptions) ([]ObjectInfo, error)
}

// Store 是本地磁盘、S3 等对象存储的统一接口。size=-1 表示上传大小未知。
type Store interface {
	Put(ctx context.Context, key string, content io.Reader, size int64) (Object, error)
	Get(ctx context.Context, key string) (io.ReadCloser, Object, error)
	Delete(ctx context.Context, key string) error
	PublicURL(key string) (string, error)
}
