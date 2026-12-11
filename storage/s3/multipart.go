package s3

import (
	"bytes"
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
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/storage"
)

// MultipartUpload 是已创建的分片上传。
type MultipartUpload struct {
	Key      string
	UploadID string
}

// MultipartPart 是已上传分片。
type MultipartPart struct {
	Number       int
	ETag         string
	Size         int64
	LastModified time.Time
}

// CompletedPart 是 Complete 时提交的分片。
type CompletedPart struct {
	Number int
	ETag   string
	Size   int64
}

const maxMultipartPartSize = 5 << 30

// CreateMultipartUpload 创建 S3 分片上传。
func (s *Store) CreateMultipartUpload(ctx context.Context, key, contentType string) (*MultipartUpload, error) {
	u, err := s.objectURL(key, url.Values{"uploads": {""}})
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	if contentType != "" {
		headers["Content-Type"] = contentType
	}
	var result struct {
		UploadID string `xml:"UploadId"`
	}
	if _, err := s.multipartDo(ctx, http.MethodPost, u, nil, headers, &result); err != nil {
		return nil, err
	}
	if result.UploadID == "" {
		return nil, errors.New("s3: missing multipart upload id")
	}
	return &MultipartUpload{Key: key, UploadID: result.UploadID}, nil
}

// UploadPart 上传一个分片（会先缓冲到临时文件计算 SigV4 摘要）。
func (s *Store) UploadPart(ctx context.Context, key, uploadID string, partNumber int, content io.Reader, size int64) (MultipartPart, error) {
	if content == nil {
		return MultipartPart{}, errors.New("s3: nil content")
	}
	if partNumber < 1 || partNumber > 10000 {
		return MultipartPart{}, errors.New("s3: part number must be 1-10000")
	}
	if size <= 0 || size > maxMultipartPartSize {
		return MultipartPart{}, fmt.Errorf("s3: part size must be 1-%d", maxMultipartPartSize)
	}
	if strings.TrimSpace(uploadID) == "" {
		return MultipartPart{}, errors.New("s3: upload id required")
	}
	temp, err := os.CreateTemp("", "rapidgo-s3-part-*")
	if err != nil {
		return MultipartPart{}, fmt.Errorf("s3: create temp part: %w", err)
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	defer temp.Close()
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hasher), io.LimitReader(&contextReader{ctx: ctx, reader: content}, size+1))
	if err != nil {
		return MultipartPart{}, fmt.Errorf("s3: buffer part: %w", err)
	}
	if written != size {
		return MultipartPart{}, storage.ErrSizeMismatch
	}
	if err := temp.Close(); err != nil {
		return MultipartPart{}, fmt.Errorf("s3: close temp part: %w", err)
	}
	payloadHash := hex.EncodeToString(hasher.Sum(nil))
	u, err := s.objectURL(key, url.Values{
		"partNumber": {strconv.Itoa(partNumber)},
		"uploadId":   {uploadID},
	})
	if err != nil {
		return MultipartPart{}, err
	}
	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return MultipartPart{}, err
		}
		file, err := os.Open(tempName)
		if err != nil {
			return MultipartPart{}, fmt.Errorf("s3: reopen part: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), file)
		if err != nil {
			_ = file.Close()
			return MultipartPart{}, fmt.Errorf("s3: build part request: %w", err)
		}
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
		s.sign(req, payloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: upload part: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return MultipartPart{}, lastErr
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			etag := resp.Header.Get("ETag")
			if etag == "" {
				return MultipartPart{}, errors.New("s3: missing part ETag")
			}
			return MultipartPart{Number: partNumber, ETag: etag, Size: size}, nil
		}
		lastErr = parseError(resp)
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return MultipartPart{}, lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return MultipartPart{}, ctx.Err()
		}
	}
	return MultipartPart{}, lastErr
}

// UploadPartBytes 是 UploadPart 的字节切片便捷方法。
func (s *Store) UploadPartBytes(ctx context.Context, key, uploadID string, partNumber int, data []byte) (MultipartPart, error) {
	return s.UploadPart(ctx, key, uploadID, partNumber, bytes.NewReader(data), int64(len(data)))
}

// CompleteMultipartUpload 完成分片上传并返回对象。
func (s *Store) CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) (storage.Object, error) {
	if len(parts) == 0 {
		return storage.Object{}, errors.New("s3: parts required")
	}
	if strings.TrimSpace(uploadID) == "" {
		return storage.Object{}, errors.New("s3: upload id required")
	}
	type xmlPart struct {
		Number int    `xml:"PartNumber"`
		ETag   string `xml:"ETag"`
	}
	request := struct {
		XMLName xml.Name  `xml:"CompleteMultipartUpload"`
		Parts   []xmlPart `xml:"Part"`
	}{}
	var total int64
	for _, part := range parts {
		if part.Number < 1 || part.Number > 10000 || strings.TrimSpace(part.ETag) == "" {
			return storage.Object{}, errors.New("s3: invalid completed part")
		}
		request.Parts = append(request.Parts, xmlPart{Number: part.Number, ETag: part.ETag})
		total += part.Size
	}
	body, err := xml.Marshal(request)
	if err != nil {
		return storage.Object{}, fmt.Errorf("s3: marshal complete request: %w", err)
	}
	u, err := s.objectURL(key, url.Values{"uploadId": {uploadID}})
	if err != nil {
		return storage.Object{}, err
	}
	var result struct {
		Key  string `xml:"Key"`
		ETag string `xml:"ETag"`
	}
	if _, err := s.multipartDo(ctx, http.MethodPost, u, body, map[string]string{"Content-Type": "application/xml"}, &result); err != nil {
		return storage.Object{}, err
	}
	if result.Key == "" {
		result.Key = key
	}
	return storage.Object{Key: result.Key, Size: total}, nil
}

// AbortMultipartUpload 取消分片上传；不存在视为成功。
func (s *Store) AbortMultipartUpload(ctx context.Context, key, uploadID string) error {
	if strings.TrimSpace(uploadID) == "" {
		return errors.New("s3: upload id required")
	}
	u, err := s.objectURL(key, url.Values{"uploadId": {uploadID}})
	if err != nil {
		return err
	}
	_, err = s.multipartDo(ctx, http.MethodDelete, u, nil, nil, nil)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return nil
}

// ListParts 列出已上传分片；返回当前页（S3 默认最多 1000 个）。
func (s *Store) ListParts(ctx context.Context, key, uploadID string) ([]MultipartPart, error) {
	if strings.TrimSpace(uploadID) == "" {
		return nil, errors.New("s3: upload id required")
	}
	u, err := s.objectURL(key, url.Values{"uploadId": {uploadID}})
	if err != nil {
		return nil, err
	}
	var result struct {
		Parts []struct {
			Number       int    `xml:"PartNumber"`
			ETag         string `xml:"ETag"`
			Size         int64  `xml:"Size"`
			LastModified string `xml:"LastModified"`
		} `xml:"Part"`
	}
	if _, err := s.multipartDo(ctx, http.MethodGet, u, nil, nil, &result); err != nil {
		return nil, err
	}
	parts := make([]MultipartPart, 0, len(result.Parts))
	for _, part := range result.Parts {
		modified, _ := time.Parse(time.RFC3339, part.LastModified)
		parts = append(parts, MultipartPart{Number: part.Number, ETag: part.ETag, Size: part.Size, LastModified: modified})
	}
	return parts, nil
}

// PresignUploadPart 生成浏览器/客户端直传分片的 SigV4 PUT URL。
func (s *Store) PresignUploadPart(key, uploadID string, partNumber int, ttl time.Duration) (string, error) {
	if strings.TrimSpace(uploadID) == "" {
		return "", errors.New("s3: upload id required")
	}
	if partNumber < 1 || partNumber > 10000 {
		return "", errors.New("s3: part number must be 1-10000")
	}
	if ttl < 0 {
		return "", errors.New("s3: presign ttl must not be negative")
	}
	if ttl == 0 {
		ttl = s.presignTTL
	}
	if ttl > 7*24*time.Hour {
		return "", errors.New("s3: presign ttl must not exceed 7 days")
	}
	u, err := s.objectURL(key, url.Values{
		"partNumber": {strconv.Itoa(partNumber)},
		"uploadId":   {uploadID},
	})
	if err != nil {
		return "", err
	}
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	datestamp := now.Format("20060102")
	scope := datestamp + "/" + s.region + "/s3/aws4_request"
	query := u.Query()
	query.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	query.Set("X-Amz-Credential", s.accessKey+"/"+scope)
	query.Set("X-Amz-Date", amzDate)
	query.Set("X-Amz-Expires", strconv.FormatInt(int64(ttl.Seconds()), 10))
	query.Set("X-Amz-SignedHeaders", "host")
	if s.sessionToken != "" {
		query.Set("X-Amz-Security-Token", s.sessionToken)
	}
	canonicalQuery := encodeS3Query(query)
	canonicalRequest := strings.Join([]string{
		http.MethodPut, u.EscapedPath(), canonicalQuery,
		"host:" + u.Host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	signature := hex.EncodeToString(hmacSHA256(s.signingKey(datestamp), []byte(stringToSign)))
	query.Set("X-Amz-Signature", signature)
	u.RawQuery = encodeS3Query(query)
	return u.String(), nil
}

func (s *Store) multipartDo(ctx context.Context, method string, u *url.URL, body []byte, headers map[string]string, out any) ([]byte, error) {
	payloadHash := sha256Hex(body)
	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
		if err != nil {
			return nil, fmt.Errorf("s3: build multipart request: %w", err)
		}
		if body != nil {
			req.ContentLength = int64(len(body))
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		s.sign(req, payloadHash)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("s3: multipart request: %w", err)
			if attempt < s.maxRetries && s.waitRetry(ctx, attempt) {
				continue
			}
			return nil, lastErr
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("s3: read multipart response: %w", readErr)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, storage.ErrNotFound
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(data) > 0 {
				if err := xml.Unmarshal(data, out); err != nil {
					return nil, fmt.Errorf("s3: decode multipart response: %w", err)
				}
			}
			return data, nil
		}
		lastErr = &Error{Status: resp.StatusCode}
		var errPayload struct {
			Code      string `xml:"Code"`
			Message   string `xml:"Message"`
			RequestID string `xml:"RequestId"`
		}
		if xml.Unmarshal(data, &errPayload) == nil && errPayload.Code != "" {
			lastErr = &Error{Status: resp.StatusCode, Code: errPayload.Code, Message: errPayload.Message, RequestID: errPayload.RequestID}
		}
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return nil, lastErr
		}
		if !s.waitRetry(ctx, attempt) {
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}
