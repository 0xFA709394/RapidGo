package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/rapidgo/rapidgo/storage"
)

// Put 上传对象。size=-1 表示未知，驱动会缓冲到临时文件并计算 SHA256；
// 声明 size 时校验实际大小，超过 MaxPutBytes 返回 storage.ErrTooLarge。
func (s *Store) Put(ctx context.Context, key string, content io.Reader, size int64) (storage.Object, error) {
	if content == nil {
		return storage.Object{}, errors.New("s3: nil content")
	}
	if size < -1 {
		return storage.Object{}, errors.New("s3: invalid declared size")
	}
	if size > s.maxPutBytes {
		return storage.Object{}, storage.ErrTooLarge
	}
	if err := validateKey(key); err != nil {
		return storage.Object{}, err
	}
	temp, err := os.CreateTemp("", "rapidgo-s3-put-*")
	if err != nil {
		return storage.Object{}, fmt.Errorf("s3: create temp file: %w", err)
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	defer temp.Close()

	hasher := sha256.New()
	// 先写临时文件并计算摘要：SigV4 需要发送前知道 payload hash，
	// 同时避免把大对象整体放进内存。
	written, err := io.Copy(io.MultiWriter(temp, hasher), io.LimitReader(&contextReader{ctx: ctx, reader: content}, s.maxPutBytes+1))
	if err != nil {
		return storage.Object{}, fmt.Errorf("s3: buffer object: %w", err)
	}
	if written > s.maxPutBytes {
		return storage.Object{}, storage.ErrTooLarge
	}
	if err := temp.Close(); err != nil {
		return storage.Object{}, fmt.Errorf("s3: close temp file: %w", err)
	}
	if size >= 0 && written != size {
		return storage.Object{}, storage.ErrSizeMismatch
	}
	payloadHash := hex.EncodeToString(hasher.Sum(nil))
	u, err := s.objectURL(key, nil)
	if err != nil {
		return storage.Object{}, err
	}

	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return storage.Object{}, err
		}
		file, err := os.Open(tempName)
		if err != nil {
			return storage.Object{}, fmt.Errorf("s3: reopen temp file: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), file)
		if err != nil {
			_ = file.Close()
			return storage.Object{}, fmt.Errorf("s3: build put request: %w", err)
		}
		req.ContentLength = written
		req.Header.Set("Content-Type", "application/octet-stream")
		s.sign(req, payloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: put object: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return storage.Object{}, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			_ = resp.Body.Close()
			return storage.Object{Key: key, Size: written}, nil
		}
		lastErr = parseError(resp)
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return storage.Object{}, lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return storage.Object{}, ctx.Err()
		}
	}
	return storage.Object{}, lastErr
}

// Get 读取对象；对象不存在返回 storage.ErrNotFound。
func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, storage.Object, error) {
	u, err := s.objectURL(key, nil)
	if err != nil {
		return nil, storage.Object{}, err
	}
	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, storage.Object{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, storage.Object{}, fmt.Errorf("s3: build get request: %w", err)
		}
		s.sign(req, emptyPayloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: get object: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return nil, storage.Object{}, lastErr
		}
		if resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			return nil, storage.Object{}, storage.ErrNotFound
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.Body, storage.Object{Key: key, Size: resp.ContentLength}, nil
		}
		lastErr = parseError(resp)
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return nil, storage.Object{}, lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return nil, storage.Object{}, ctx.Err()
		}
	}
	return nil, storage.Object{}, lastErr
}

// Delete 删除对象；对象不存在返回 nil，与本地存储语义一致。
func (s *Store) Delete(ctx context.Context, key string) error {
	u, err := s.objectURL(key, nil)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
		if err != nil {
			return fmt.Errorf("s3: build delete request: %w", err)
		}
		s.sign(req, emptyPayloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: delete object: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return lastErr
		}
		if (resp.StatusCode >= 200 && resp.StatusCode < 300) || resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			return nil
		}
		lastErr = parseError(resp)
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return ctx.Err()
		}
	}
	return lastErr
}

// List 使用 ListObjectsV2 按 key 字典序返回对象；After 作为 start-after 使用。
func (s *Store) List(ctx context.Context, opts storage.ListOptions) ([]storage.ObjectInfo, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 1000 {
		limit = 1000
	}
	query := url.Values{}
	query.Set("list-type", "2")
	query.Set("max-keys", strconv.Itoa(limit))
	if opts.Prefix != "" {
		query.Set("prefix", opts.Prefix)
	}
	if opts.After != "" {
		query.Set("start-after", opts.After)
	}
	u, err := s.bucketURL(query)
	if err != nil {
		return nil, err
	}
	data, err := s.doBytes(ctx, u, http.MethodGet)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Contents []struct {
			Key          string `xml:"Key"`
			Size         int64  `xml:"Size"`
			LastModified string `xml:"LastModified"`
		} `xml:"Contents"`
	}
	if err := xml.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("s3: parse list response: %w", err)
	}
	out := make([]storage.ObjectInfo, 0, len(payload.Contents))
	for _, item := range payload.Contents {
		info := storage.ObjectInfo{Key: item.Key, Size: item.Size}
		if ts, err := time.Parse(time.RFC3339, item.LastModified); err == nil {
			info.ModTime = ts
		}
		out = append(out, info)
	}
	return out, nil
}

// PublicURL 返回公开访问地址；未配置 PublicBaseURL 时返回 storage.ErrPublicURLUnsupported。
func (s *Store) PublicURL(key string) (string, error) {
	if s.publicBase == "" {
		return "", storage.ErrPublicURLUnsupported
	}
	if err := validateKey(key); err != nil {
		return "", err
	}
	return s.publicBase + "/" + encodeS3Path(key), nil
}

// HealthCheck 通过 HeadBucket 验证凭据与桶可用性。
func (s *Store) HealthCheck(ctx context.Context) error {
	u, err := s.bucketURL(nil)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return fmt.Errorf("s3: build head bucket request: %w", err)
	}
	s.sign(req, emptyPayloadHash)
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("s3: head bucket: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return &Error{Status: resp.StatusCode, Code: strconv.Itoa(resp.StatusCode), Message: "health check failed"}
}

func (s *Store) doBytes(ctx context.Context, u *url.URL, method string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if err != nil {
			return nil, fmt.Errorf("s3: build request: %w", err)
		}
		s.sign(req, emptyPayloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: request: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return nil, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			defer resp.Body.Close()
			data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			if err != nil {
				return nil, fmt.Errorf("s3: read response: %w", err)
			}
			return data, nil
		}
		lastErr = parseError(resp)
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return nil, lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func (s *Store) waitRetry(ctx context.Context, attempt int) bool {
	d := s.retryBackoff
	for i := 0; i < attempt; i++ {
		d *= 2
		if d > 5*time.Second {
			d = 5 * time.Second
			break
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
