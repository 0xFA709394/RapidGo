package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// LocalOptions 配置本地对象存储。
type LocalOptions struct {
	Root          string
	BaseURL       string
	MaxBytes      int64
	DirectoryMode fs.FileMode
	FileMode      fs.FileMode
}

// Local 将对象保存到 Root 目录下，Put 使用同目录临时文件原子替换目标。
type Local struct {
	root     string
	baseURL  string
	maxBytes int64
	dirMode  fs.FileMode
	fileMode fs.FileMode
}

var (
	_ Store  = (*Local)(nil)
	_ Lister = (*Local)(nil)
)

// NewLocal 创建本地对象存储。MaxBytes 零值默认 32 MiB。
func NewLocal(opts LocalOptions) (*Local, error) {
	if opts.Root == "" {
		return nil, errors.New("storage: local root required")
	}
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve root: %w", err)
	}
	if opts.MaxBytes < 0 {
		return nil, errors.New("storage: negative local max bytes")
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 32 << 20
	}
	if opts.DirectoryMode == 0 {
		opts.DirectoryMode = 0o755
	}
	if opts.FileMode == 0 {
		opts.FileMode = 0o644
	}
	if opts.BaseURL != "" {
		parsed, err := url.Parse(opts.BaseURL)
		if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("storage: invalid local base URL %q", opts.BaseURL)
		}
	}
	if err := os.MkdirAll(root, opts.DirectoryMode); err != nil {
		return nil, fmt.Errorf("storage: create root: %w", err)
	}
	return &Local{
		root:     root,
		baseURL:  strings.TrimSuffix(opts.BaseURL, "/"),
		maxBytes: opts.MaxBytes,
		dirMode:  opts.DirectoryMode,
		fileMode: opts.FileMode,
	}, nil
}

// Put 写入对象并返回实际大小；声明 size 时必须与实际内容一致。
func (l *Local) Put(ctx context.Context, key string, content io.Reader, size int64) (Object, error) {
	fullPath, err := l.fullPath(key)
	if err != nil {
		return Object{}, err
	}
	if content == nil {
		return Object{}, errors.New("storage: nil content")
	}
	if size < -1 {
		return Object{}, errors.New("storage: invalid declared size")
	}
	if size > l.maxBytes {
		return Object{}, ErrTooLarge
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), l.dirMode); err != nil {
		return Object{}, fmt.Errorf("storage: create object directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(fullPath), ".rapidgo-upload-*")
	if err != nil {
		return Object{}, fmt.Errorf("storage: create temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)

	limit := l.maxBytes
	if size >= 0 && size < limit {
		limit = size
	}
	written, copyErr := io.Copy(temporary, io.LimitReader(&contextReader{ctx: ctx, reader: content}, limit+1))
	if copyErr != nil {
		_ = temporary.Close()
		return Object{}, fmt.Errorf("storage: write object: %w", copyErr)
	}
	if written > l.maxBytes {
		_ = temporary.Close()
		return Object{}, ErrTooLarge
	}
	if size >= 0 && written != size {
		_ = temporary.Close()
		return Object{}, ErrSizeMismatch
	}
	if err := temporary.Chmod(l.fileMode); err != nil {
		_ = temporary.Close()
		return Object{}, fmt.Errorf("storage: set object mode: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return Object{}, fmt.Errorf("storage: sync object: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return Object{}, fmt.Errorf("storage: close object: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Object{}, err
	}
	if err := os.Rename(temporaryPath, fullPath); err != nil {
		return Object{}, fmt.Errorf("storage: commit object: %w", err)
	}
	// 目录 fsync 保证 rename 在崩溃后仍可见；部分平台不支持，失败不回滚已提交对象。
	if dir, err := os.Open(filepath.Dir(fullPath)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return Object{Key: key, Size: written}, nil
}

// Get 流式打开对象，调用方负责关闭返回的 ReadCloser。
func (l *Local) Get(ctx context.Context, key string) (io.ReadCloser, Object, error) {
	if err := ctx.Err(); err != nil {
		return nil, Object{}, err
	}
	fullPath, err := l.fullPath(key)
	if err != nil {
		return nil, Object{}, err
	}
	file, err := os.Open(fullPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, Object{}, ErrNotFound
	}
	if err != nil {
		return nil, Object{}, fmt.Errorf("storage: open object: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, Object{}, fmt.Errorf("storage: stat object: %w", err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, Object{}, errors.New("storage: object is not a regular file")
	}
	return file, Object{Key: key, Size: info.Size()}, nil
}

// Delete 删除对象；对象不存在时返回 nil。
func (l *Local) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fullPath, err := l.fullPath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage: delete object: %w", err)
	}
	return nil
}

// PublicURL 返回 BaseURL 与转义后对象 key 组成的地址。
func (l *Local) PublicURL(key string) (string, error) {
	if l.baseURL == "" {
		return "", ErrPublicURLUnsupported
	}
	if _, err := l.fullPath(key); err != nil {
		return "", err
	}
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return l.baseURL + "/" + strings.Join(parts, "/"), nil
}

// List 按 Key 字典序返回指定前缀下的对象，After 用于继续下一页。
func (l *Local) List(ctx context.Context, opts ListOptions) ([]ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	prefix := strings.TrimSuffix(opts.Prefix, "/")
	start := l.root
	if prefix != "" {
		full, err := l.fullPath(prefix)
		if err != nil {
			return nil, err
		}
		start = full
	}
	if _, err := os.Stat(start); errors.Is(err, os.ErrNotExist) {
		return []ObjectInfo{}, nil
	} else if err != nil {
		return nil, fmt.Errorf("storage: stat list prefix: %w", err)
	}

	objects := make([]ObjectInfo, 0, limit)
	err := filepath.WalkDir(start, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || strings.HasPrefix(entry.Name(), ".rapidgo-") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(l.root, current)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(relative)
		if opts.After != "" && key <= opts.After {
			return nil
		}
		objects = append(objects, ObjectInfo{Key: key, Size: info.Size(), ModTime: info.ModTime()})
		if len(objects) >= limit {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("storage: list objects: %w", err)
	}
	return objects, nil
}

func (l *Local) fullPath(key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") || strings.ContainsRune(key, 0) {
		return "", ErrInvalidKey
	}
	clean := path.Clean(key)
	if clean != key || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", ErrInvalidKey
	}
	return filepath.Join(l.root, filepath.FromSlash(key)), nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
