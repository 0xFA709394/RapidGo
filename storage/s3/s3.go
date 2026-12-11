// Package s3 提供兼容 Amazon S3 / MinIO / 阿里云 OSS（S3 模式）等
// 对象存储的驱动，实现 storage.Store 与 storage.Lister，
// 并支持 SigV4 预签名下载 URL。
package s3

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/storage"
)

// Config 配置 S3 兼容存储。
type Config struct {
	Endpoint      string // 例如 https://s3.amazonaws.com 或 http://127.0.0.1:9000
	Region        string // 默认 us-east-1
	Bucket        string
	AccessKey     string
	SecretKey     string
	SessionToken  string
	PathStyle     bool   // MinIO 通常为 true；AWS 虚拟主机风格为 false
	PublicBaseURL string // 公开访问前缀；为空时 PublicURL 返回 ErrPublicURLUnsupported

	HTTPClient   *http.Client
	Timeout      time.Duration
	MaxPutBytes  int64
	MaxRetries   int
	RetryBackoff time.Duration
	PresignTTL   time.Duration

	// Now 用于确定性签名测试；生产环境留空。
	Now func() time.Time
}

// Store 是 S3 兼容对象存储驱动。
type Store struct {
	endpoint     *url.URL
	region       string
	bucket       string
	accessKey    string
	secretKey    string
	sessionToken string
	pathStyle    bool
	publicBase   string
	client       *http.Client
	maxPutBytes  int64
	maxRetries   int
	retryBackoff time.Duration
	presignTTL   time.Duration
	now          func() time.Time
}

var (
	_ storage.Store  = (*Store)(nil)
	_ storage.Lister = (*Store)(nil)
)

// Error 是 S3 返回的错误响应。
type Error struct {
	Status    int
	Code      string
	Message   string
	RequestID string
}

func (e *Error) Error() string {
	if e == nil {
		return "s3: error"
	}
	return fmt.Sprintf("s3: %s (%d): %s", e.Code, e.Status, e.Message)
}

// New 创建 S3 存储驱动。
func New(cfg Config) (*Store, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("s3: invalid endpoint %q", cfg.Endpoint)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("s3: endpoint must not contain query or fragment")
	}
	if strings.TrimSpace(cfg.Bucket) == "" || strings.Contains(cfg.Bucket, "/") {
		return nil, fmt.Errorf("s3: invalid bucket %q", cfg.Bucket)
	}
	if strings.TrimSpace(cfg.AccessKey) == "" || strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, fmt.Errorf("s3: access key and secret required")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.MaxPutBytes < 0 {
		return nil, fmt.Errorf("s3: max put bytes must not be negative")
	}
	if cfg.MaxPutBytes == 0 {
		cfg.MaxPutBytes = 5 << 30 // S3 单次 PUT 上限 5 GiB
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("s3: max retries must not be negative")
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	if cfg.PresignTTL <= 0 {
		cfg.PresignTTL = 15 * time.Minute
	}
	if cfg.PresignTTL > 7*24*time.Hour {
		return nil, fmt.Errorf("s3: presign ttl must not exceed 7 days")
	}
	if cfg.PublicBaseURL != "" {
		base, err := url.Parse(cfg.PublicBaseURL)
		if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" ||
			base.RawQuery != "" || base.Fragment != "" {
			return nil, fmt.Errorf("s3: invalid public base url %q", cfg.PublicBaseURL)
		}
	}
	if cfg.Timeout < 0 {
		return nil, fmt.Errorf("s3: timeout must not be negative")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Store{
		endpoint:     u,
		region:       cfg.Region,
		bucket:       cfg.Bucket,
		accessKey:    cfg.AccessKey,
		secretKey:    cfg.SecretKey,
		sessionToken: cfg.SessionToken,
		pathStyle:    cfg.PathStyle,
		publicBase:   strings.TrimSuffix(cfg.PublicBaseURL, "/"),
		client:       client,
		maxPutBytes:  cfg.MaxPutBytes,
		maxRetries:   cfg.MaxRetries,
		retryBackoff: cfg.RetryBackoff,
		presignTTL:   cfg.PresignTTL,
		now:          cfg.Now,
	}, nil
}

// objectURL 构造对象 URL 和规范的未编码查询串。
func (s *Store) objectURL(key string, query url.Values) (*url.URL, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	u, err := s.urlForPath(s.objectPath(key), query)
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) bucketURL(query url.Values) (*url.URL, error) {
	return s.urlForPath(s.bucketPath(), query)
}

func (s *Store) objectPath(key string) string {
	base := strings.TrimSuffix(s.endpoint.EscapedPath(), "/")
	encoded := encodeS3Path(key)
	if s.pathStyle {
		return base + "/" + encodeS3Segment(s.bucket) + "/" + encoded
	}
	return base + "/" + encoded
}

func (s *Store) bucketPath() string {
	base := strings.TrimSuffix(s.endpoint.EscapedPath(), "/")
	if s.pathStyle {
		return base + "/" + encodeS3Segment(s.bucket)
	}
	return base + "/"
}

func (s *Store) urlForPath(path string, query url.Values) (*url.URL, error) {
	scheme := s.endpoint.Scheme
	host := s.endpoint.Host
	if !s.pathStyle {
		host = s.bucket + "." + host
	}
	raw := scheme + "://" + host + path
	if len(query) > 0 {
		raw += "?" + encodeS3Query(query)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("s3: build url: %w", err)
	}
	return u, nil
}

func validateKey(key string) error {
	if key == "" || len(key) > 1024 || strings.HasPrefix(key, "/") || strings.ContainsRune(key, 0) {
		return storage.ErrInvalidKey
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." {
			return storage.ErrInvalidKey
		}
	}
	return nil
}

func encodeS3Path(key string) string {
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = encodeS3Segment(parts[i])
	}
	return strings.Join(parts, "/")
}

// encodeS3Segment 按 SigV4 规则保留 A-Z a-z 0-9 - _ . ~，其余百分号编码。
func encodeS3Segment(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0F])
		}
	}
	return b.String()
}

func encodeS3Query(values url.Values) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys {
		items := append([]string(nil), values[key]...)
		sort.Strings(items)
		for _, item := range items {
			parts = append(parts, encodeS3Segment(key)+"="+encodeS3Segment(item))
		}
	}
	return strings.Join(parts, "&")
}

// sign 为请求添加 SigV4 Authorization 头。payloadHash 是请求体的 SHA256 十六进制。
func (s *Store) sign(req *http.Request, payloadHash string) {
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	datestamp := now.Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if s.sessionToken != "" {
		req.Header.Set("x-amz-security-token", s.sessionToken)
		headers["x-amz-security-token"] = s.sessionToken
	}
	signedHeaders := make([]string, 0, len(headers))
	for key := range headers {
		signedHeaders = append(signedHeaders, key)
	}
	sort.Strings(signedHeaders)
	var canonicalHeaders strings.Builder
	for _, key := range signedHeaders {
		canonicalHeaders.WriteString(key)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(strings.TrimSpace(headers[key]))
		canonicalHeaders.WriteString("\n")
	}
	signed := strings.Join(signedHeaders, ";")
	canonicalRequest := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		encodeS3Query(req.URL.Query()),
		canonicalHeaders.String(),
		signed,
		payloadHash,
	}, "\n")
	scope := datestamp + "/" + s.region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	signature := hex.EncodeToString(hmacSHA256(s.signingKey(datestamp), []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.accessKey+"/"+scope+
		", SignedHeaders="+signed+", Signature="+signature)
}

func (s *Store) signingKey(datestamp string) []byte {
	dateKey := hmacSHA256([]byte("AWS4"+s.secretKey), []byte(datestamp))
	regionKey := hmacSHA256(dateKey, []byte(s.region))
	serviceKey := hmacSHA256(regionKey, []byte("s3"))
	return hmacSHA256(serviceKey, []byte("aws4_request"))
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// emptyPayloadHash 是空请求体的 SHA256。
var emptyPayloadHash = sha256Hex(nil)

// PresignGet 生成私有对象的 SigV4 下载 URL。
func (s *Store) PresignGet(key string, ttl time.Duration) (string, error) {
	if ttl < 0 {
		return "", fmt.Errorf("s3: presign ttl must not be negative")
	}
	if ttl == 0 {
		ttl = s.presignTTL
	}
	if ttl > 7*24*time.Hour {
		return "", fmt.Errorf("s3: presign ttl must not exceed 7 days")
	}
	u, err := s.objectURL(key, nil)
	if err != nil {
		return "", err
	}
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	datestamp := now.Format("20060102")
	scope := datestamp + "/" + s.region + "/s3/aws4_request"
	query := url.Values{}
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
		http.MethodGet,
		u.EscapedPath(),
		canonicalQuery,
		"host:" + u.Host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	signature := hex.EncodeToString(hmacSHA256(s.signingKey(datestamp), []byte(stringToSign)))
	query.Set("X-Amz-Signature", signature)
	u.RawQuery = encodeS3Query(query)
	return u.String(), nil
}

// SignedURL 是 PresignGet 的别名。
func (s *Store) SignedURL(key string, ttl time.Duration) (string, error) {
	return s.PresignGet(key, ttl)
}

func parseError(resp *http.Response) error {
	defer resp.Body.Close()
	var payload struct {
		Code      string `xml:"Code"`
		Message   string `xml:"Message"`
		RequestID string `xml:"RequestId"`
	}
	body := make([]byte, 0, 1024)
	buf := make([]byte, 1024)
	for len(body) < 64*1024 {
		n, err := resp.Body.Read(buf)
		body = append(body, buf[:n]...)
		if err != nil {
			break
		}
	}
	_ = xml.Unmarshal(body, &payload)
	if payload.Code == "" {
		payload.Code = strconv.Itoa(resp.StatusCode)
	}
	if payload.Message == "" {
		payload.Message = strings.TrimSpace(string(bytes.TrimSpace(body)))
		if len(payload.Message) > 512 {
			payload.Message = payload.Message[:512]
		}
	}
	return &Error{Status: resp.StatusCode, Code: payload.Code, Message: payload.Message, RequestID: payload.RequestID}
}
