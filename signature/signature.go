// Package signature 实现基于 HMAC-SHA256 的开放 API 请求签名：
// 对方法、路径、查询串、key ID、时间戳、nonce 与请求体摘要签名，
// 提供服务端验证中间件、客户端签名器与防重放 nonce 存储。
package signature

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

var (
	ErrInvalidConfig = errors.New("signature: invalid config")
	ErrUnknownKey    = errors.New("signature: unknown key")
	ErrSignature     = errors.New("signature: invalid signature")
	ErrExpired       = errors.New("signature: timestamp outside tolerance")
	ErrReplay        = errors.New("signature: replayed nonce")
)

// 默认签名头。
const (
	HeaderKeyID     = "X-Signature-Key"
	HeaderTimestamp = "X-Signature-Timestamp"
	HeaderNonce     = "X-Signature-Nonce"
	HeaderSignature = "X-Signature"
)

// HeaderNames 允许兼容调用方已有的 Header 约定。
type HeaderNames struct {
	KeyID     string
	Timestamp string
	Nonce     string
	Signature string
}

// DefaultHeaders 返回默认签名头名称。
func DefaultHeaders() HeaderNames {
	return HeaderNames{
		KeyID: HeaderKeyID, Timestamp: HeaderTimestamp,
		Nonce: HeaderNonce, Signature: HeaderSignature,
	}
}

func normalizeHeaders(names HeaderNames) (HeaderNames, error) {
	defaults := DefaultHeaders()
	if names.KeyID == "" {
		names.KeyID = defaults.KeyID
	}
	if names.Timestamp == "" {
		names.Timestamp = defaults.Timestamp
	}
	if names.Nonce == "" {
		names.Nonce = defaults.Nonce
	}
	if names.Signature == "" {
		names.Signature = defaults.Signature
	}
	seen := map[string]bool{}
	for _, name := range []string{names.KeyID, names.Timestamp, names.Nonce, names.Signature} {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n:") {
			return HeaderNames{}, fmt.Errorf("%w: invalid header name", ErrInvalidConfig)
		}
		canonical := http.CanonicalHeaderKey(name)
		if seen[canonical] {
			return HeaderNames{}, fmt.Errorf("%w: duplicate header name", ErrInvalidConfig)
		}
		seen[canonical] = true
	}
	return names, nil
}

// KeyStore 按 key ID 查找 HMAC 密钥。
type KeyStore interface {
	Key(ctx context.Context, keyID string) ([]byte, error)
}

// StaticKeyStore 是并发安全的静态密钥表，支持热添加/删除。
type StaticKeyStore struct {
	mu   sync.RWMutex
	keys map[string][]byte
}

// NewStaticKeyStore 创建密钥表；key 长度至少 16 字节。
func NewStaticKeyStore(keys map[string]string) (*StaticKeyStore, error) {
	store := &StaticKeyStore{keys: map[string][]byte{}}
	for id, secret := range keys {
		if err := store.Set(id, secret); err != nil {
			return nil, err
		}
	}
	return store, nil
}

// Set 添加/替换密钥。
func (s *StaticKeyStore) Set(keyID, secret string) error {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || len(keyID) > 64 || strings.ContainsAny(keyID, "\r\n\x00") {
		return fmt.Errorf("%w: invalid key id", ErrInvalidConfig)
	}
	if len(secret) < 16 {
		return fmt.Errorf("%w: secret must be at least 16 bytes", ErrInvalidConfig)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[string][]byte{}
	}
	s.keys[keyID] = []byte(secret)
	return nil
}

// Delete 删除密钥。
func (s *StaticKeyStore) Delete(keyID string) {
	s.mu.Lock()
	delete(s.keys, keyID)
	s.mu.Unlock()
}

// Key 返回密钥副本。
func (s *StaticKeyStore) Key(ctx context.Context, keyID string) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	key, ok := s.keys[keyID]
	s.mu.RUnlock()
	if !ok {
		return nil, ErrUnknownKey
	}
	return append([]byte(nil), key...), nil
}

// NonceStore 记录已使用 nonce；Use 必须原子写入并返回是否首次使用。
type NonceStore interface {
	Use(ctx context.Context, nonce string, ttl time.Duration) (bool, error)
}

// MemoryNonceStore 是进程内 nonce 存储，适合单实例。
type MemoryNonceStore struct {
	mu      sync.Mutex
	entries map[string]time.Time
	max     int
}

// NewMemoryNonceStore 创建内存 nonce 存储；maxEntries<=0 使用 100000。
func NewMemoryNonceStore(maxEntries int) *MemoryNonceStore {
	if maxEntries <= 0 {
		maxEntries = 100000
	}
	return &MemoryNonceStore{entries: map[string]time.Time{}, max: maxEntries}
}

// Use 原子登记 nonce；已存在且未过期返回 false。
func (s *MemoryNonceStore) Use(ctx context.Context, nonce string, ttl time.Duration) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	if nonce == "" || ttl <= 0 {
		return false, fmt.Errorf("%w: nonce and ttl required", ErrInvalidConfig)
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if expiry, ok := s.entries[nonce]; ok && now.Before(expiry) {
		return false, nil
	}
	if len(s.entries) >= s.max {
		for key, expiry := range s.entries {
			if !now.Before(expiry) {
				delete(s.entries, key)
			}
		}
		if len(s.entries) >= s.max {
			for key := range s.entries {
				delete(s.entries, key)
				break
			}
		}
	}
	s.entries[nonce] = now.Add(ttl)
	return true, nil
}

// CanonicalRequest 返回待签名原文。
func CanonicalRequest(method, path, query, keyID, timestamp, nonce, bodySHA256 string) string {
	return strings.Join([]string{
		strings.ToUpper(method), path, query, keyID, timestamp, nonce, bodySHA256,
	}, "\n")
}

// BodySHA256 返回请求体小写十六进制摘要。
func BodySHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func sign(secret []byte, canonical string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// Signer 生成签名请求头。
type Signer struct {
	keyID   string
	secret  []byte
	headers HeaderNames
	now     func() time.Time
	nonce   func() string
}

// SignerOption 配置 Signer。
type SignerOption func(*Signer)

// WithSignerHeaders 设置自定义签名头名称。
func WithSignerHeaders(headers HeaderNames) SignerOption {
	return func(s *Signer) {
		if normalized, err := normalizeHeaders(headers); err == nil {
			s.headers = normalized
		}
	}
}

// WithSignerClock 设置签名时钟（测试用）。
func WithSignerClock(now func() time.Time) SignerOption {
	return func(s *Signer) {
		if now != nil {
			s.now = now
		}
	}
}

// WithSignerNonce 设置 nonce 生成函数（测试用）。
func WithSignerNonce(nonce func() string) SignerOption {
	return func(s *Signer) {
		if nonce != nil {
			s.nonce = nonce
		}
	}
}

// NewSigner 创建客户端签名器。
func NewSigner(keyID, secret string, opts ...SignerOption) (*Signer, error) {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" || len(keyID) > 64 || strings.ContainsAny(keyID, "\r\n\x00") {
		return nil, fmt.Errorf("%w: invalid key id", ErrInvalidConfig)
	}
	if len(secret) < 16 {
		return nil, fmt.Errorf("%w: secret must be at least 16 bytes", ErrInvalidConfig)
	}
	signer := &Signer{
		keyID:   keyID,
		secret:  []byte(secret),
		headers: DefaultHeaders(),
		now:     time.Now,
		nonce:   randomNonce,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(signer)
		}
	}
	return signer, nil
}

// Sign 使用显式 body 签名请求。
func (s *Signer) Sign(req *http.Request, body []byte) error {
	if s == nil || req == nil || req.URL == nil {
		return fmt.Errorf("%w: signer and request required", ErrInvalidConfig)
	}
	timestamp := strconv.FormatInt(s.now().Unix(), 10)
	nonce := s.nonce()
	if nonce == "" || len(nonce) > 128 {
		return fmt.Errorf("%w: invalid nonce", ErrInvalidConfig)
	}
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := CanonicalRequest(req.Method, path, req.URL.Query().Encode(), s.keyID, timestamp, nonce, BodySHA256(body))
	req.Header.Set(s.headers.KeyID, s.keyID)
	req.Header.Set(s.headers.Timestamp, timestamp)
	req.Header.Set(s.headers.Nonce, nonce)
	req.Header.Set(s.headers.Signature, sign(s.secret, canonical))
	return nil
}

// SignRequest 读取并恢复 req.Body 后签名。
func (s *Signer) SignRequest(req *http.Request) error {
	if req == nil {
		return fmt.Errorf("%w: request required", ErrInvalidConfig)
	}
	var body []byte
	if req.Body != nil {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return fmt.Errorf("signature: read request body: %w", err)
		}
		_ = req.Body.Close()
		body = data
		req.Body = io.NopCloser(bytes.NewReader(data))
	}
	return s.Sign(req, body)
}

func randomNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf)
}

// VerifierOptions 配置服务端签名验证中间件。
type VerifierOptions struct {
	Keys         KeyStore
	Nonces       NonceStore
	Tolerance    time.Duration // 默认 5m
	MaxBodyBytes int64         // 默认 10 MiB
	Headers      HeaderNames
	Now          func() time.Time
}

// HMACVerifier 验证请求签名、时间戳与 nonce，并在成功后恢复 Body 供 Bind 使用。
func HMACVerifier(opts VerifierOptions) (httpx.Middleware, error) {
	if opts.Keys == nil {
		return nil, fmt.Errorf("%w: key store required", ErrInvalidConfig)
	}
	if opts.Nonces == nil {
		opts.Nonces = NewMemoryNonceStore(0)
	}
	if opts.Tolerance <= 0 {
		opts.Tolerance = 5 * time.Minute
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = 10 << 20
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	headers, err := normalizeHeaders(opts.Headers)
	if err != nil {
		return nil, err
	}
	nonceTTL := opts.Tolerance * 2
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil {
				r.Body = http.NoBody
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, opts.MaxBodyBytes+1))
			if err != nil {
				writeUnauthorized(w, "read body failed")
				return
			}
			if int64(len(body)) > opts.MaxBodyBytes {
				_ = httpx.WriteEnvelope(w, http.StatusRequestEntityTooLarge, errorsx.CodeBadRequest, "request body too large", nil, nil)
				return
			}
			keyID := strings.TrimSpace(r.Header.Get(headers.KeyID))
			timestamp := strings.TrimSpace(r.Header.Get(headers.Timestamp))
			nonce := strings.TrimSpace(r.Header.Get(headers.Nonce))
			signature := strings.TrimSpace(r.Header.Get(headers.Signature))
			if keyID == "" || timestamp == "" || nonce == "" || signature == "" || len(nonce) > 128 {
				writeUnauthorized(w, "missing signature")
				return
			}
			ts, err := strconv.ParseInt(timestamp, 10, 64)
			if err != nil {
				writeUnauthorized(w, "invalid timestamp")
				return
			}
			if diff := opts.Now().Sub(time.Unix(ts, 0)); diff > opts.Tolerance || diff < -opts.Tolerance {
				writeUnauthorized(w, "signature expired")
				return
			}
			secret, err := opts.Keys.Key(r.Context(), keyID)
			if err != nil {
				writeUnauthorized(w, "unknown key")
				return
			}
			path := r.URL.EscapedPath()
			if path == "" {
				path = "/"
			}
			canonical := CanonicalRequest(r.Method, path, r.URL.Query().Encode(), keyID, timestamp, nonce, BodySHA256(body))
			expected := sign(secret, canonical)
			if !hmac.Equal([]byte(expected), []byte(strings.ToLower(signature))) {
				writeUnauthorized(w, "invalid signature")
				return
			}
			fresh, err := opts.Nonces.Use(r.Context(), keyID+"\x00"+nonce, nonceTTL)
			if err != nil || !fresh {
				writeUnauthorized(w, "invalid nonce")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
		})
	}, nil
}

func writeUnauthorized(w http.ResponseWriter, message string) {
	_ = httpx.WriteEnvelope(w, http.StatusUnauthorized, errorsx.CodeUnauthorized, message, nil, nil)
}
