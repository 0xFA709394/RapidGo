package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidURLSignature 表示签名无效或对象 key 被篡改。
	ErrInvalidURLSignature = errors.New("storage: invalid URL signature")
	// ErrURLExpired 表示签名 URL 已过期。
	ErrURLExpired = errors.New("storage: signed URL expired")
)

// URLSigner 为私有对象生成带过期时间的 HMAC-SHA256 下载签名。
type URLSigner struct {
	secret []byte
}

// NewURLSigner 创建签名器，secret 必须非空且应使用独立高熵密钥。
func NewURLSigner(secret string) (*URLSigner, error) {
	if secret == "" {
		return nil, errors.New("storage: URL signing secret required")
	}
	return &URLSigner{secret: []byte(secret)}, nil
}

// SignedURL 生成 baseURL + 转义 key + expires + signature。ttl 必须大于零。
func (s *URLSigner) SignedURL(baseURL, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", errors.New("storage: signed URL TTL must be positive")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("storage: invalid signed base URL")
	}
	expires := time.Now().Add(ttl).Unix()
	signature, err := s.Signature(key, expires)
	if err != nil {
		return "", err
	}
	escapedBasePath := strings.TrimSuffix(parsed.EscapedPath(), "/")
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	query := url.Values{}
	query.Set("expires", strconv.FormatInt(expires, 10))
	query.Set("signature", signature)
	parsed.Path = strings.TrimSuffix(parsed.Path, "/") + "/" + key
	parsed.RawPath = escapedBasePath + "/" + strings.Join(parts, "/")
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// Signature 计算对象 key 和过期 Unix 秒的签名。
func (s *URLSigner) Signature(key string, expires int64) (string, error) {
	if key == "" || strings.ContainsRune(key, 0) || expires <= 0 {
		return "", errors.New("storage: invalid signed URL input")
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(key))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(strconv.FormatInt(expires, 10)))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// Verify 常量时间校验签名并检查当前时间是否已过期。
func (s *URLSigner) Verify(key string, expires int64, signature string) error {
	expected, err := s.Signature(key, expires)
	if err != nil {
		return err
	}
	expectedBytes, _ := hex.DecodeString(expected)
	provided, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(provided, expectedBytes) {
		return ErrInvalidURLSignature
	}
	if time.Now().Unix() > expires {
		return ErrURLExpired
	}
	return nil
}
