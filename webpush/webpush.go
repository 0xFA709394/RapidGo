// Package webpush 实现 Web Push 协议：VAPID 身份认证、RFC 8291 aes128gcm
// 载荷加密与推送投递，用于浏览器 Service Worker 通知。
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/rapidgo/rapidgo/metrics"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	httpclient "github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/internal/hkdf"
)

var (
	ErrInvalidConfig       = errors.New("webpush: invalid config")
	ErrInvalidSubscription = errors.New("webpush: invalid subscription")
	ErrGone                = errors.New("webpush: subscription gone")
	ErrTooLarge            = errors.New("webpush: payload too large")
)

// Error 是推送服务返回的 HTTP 错误。
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e == nil {
		return "webpush: error"
	}
	return fmt.Sprintf("webpush: status %d: %s", e.Status, e.Message)
}

// Unwrap 让 404/410 可通过 errors.Is(err, ErrGone) 判断。
func (e *Error) Unwrap() error {
	if e != nil && (e.Status == http.StatusNotFound || e.Status == http.StatusGone) {
		return ErrGone
	}
	return nil
}

// Config 配置 Web Push 发送器。
type Config struct {
	VAPIDPublicKey  string // base64url 未压缩 P-256 公钥（65 字节）
	VAPIDPrivateKey string // base64url 原始 32 字节私钥
	Subject         string // mailto: 或 https 联系地址

	TTL     time.Duration // 默认 12h
	Urgency string        // very-low / low / normal / high
	Topic   string        // 可选的合并主题，最多 32 字符

	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址，
	// 用于不可信 PushSubscription endpoint 的 SSRF 防护；与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	// AllowedHosts 非空时只允许 Push endpoint 的目标 host；支持 example.com 与 *.example.com。
	AllowedHosts []string
	// OnBlocked 接收 SSRF/白名单拒绝回调。
	OnBlocked    func(host, reason string)
	Metrics      *metrics.Metrics
	Timeout      time.Duration
	MaxRetries   int
	RetryBackoff time.Duration

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

// Subscription 是浏览器 PushSubscription。
type Subscription struct {
	Endpoint string `json:"endpoint"`
	P256DH   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// Notification 是常用的 Service Worker 通知负载。
type Notification struct {
	Title string         `json:"title"`
	Body  string         `json:"body,omitempty"`
	Icon  string         `json:"icon,omitempty"`
	Badge string         `json:"badge,omitempty"`
	Image string         `json:"image,omitempty"`
	Tag   string         `json:"tag,omitempty"`
	URL   string         `json:"url,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}

// Result 是推送结果。
type Result struct {
	Status    int
	MessageID string
	Provider  string
}

// Sender 是 Web Push 发送器。
type Sender struct {
	privateKey *ecdsa.PrivateKey
	publicKey  []byte
	subject    string
	ttl        time.Duration
	urgency    string
	topic      string
	client     *http.Client
	maxRetries int
	backoff    time.Duration
	now        func() time.Time
	metrics    *metrics.Metrics

	mu     sync.Mutex
	tokens map[string]vapidToken
}

type vapidToken struct {
	value   string
	expires time.Time
}

// GenerateVAPIDKeys 生成一对 base64url 编码的 VAPID 公私钥。
func GenerateVAPIDKeys() (publicKey, privateKey string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("webpush: generate vapid key: %w", err)
	}
	pub := elliptic.Marshal(elliptic.P256(), key.X, key.Y)
	priv := make([]byte, 32)
	key.D.FillBytes(priv)
	return base64.RawURLEncoding.EncodeToString(pub), base64.RawURLEncoding.EncodeToString(priv), nil
}

// New 创建 Web Push 发送器。
func New(cfg Config) (*Sender, error) {
	if err := (httpclient.OutboundPolicy{BlockPrivateNetworks: cfg.BlockPrivateNetworks, AllowedHosts: cfg.AllowedHosts}).Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.VAPIDPrivateKey) == "" {
		return nil, fmt.Errorf("%w: vapid private key required", ErrInvalidConfig)
	}
	if !validSubject(cfg.Subject) {
		return nil, fmt.Errorf("%w: vapid subject must be mailto: or https url", ErrInvalidConfig)
	}
	privateBytes, err := decodeBase64URL(cfg.VAPIDPrivateKey)
	if err != nil || len(privateBytes) != 32 {
		return nil, fmt.Errorf("%w: vapid private key must be 32 bytes", ErrInvalidConfig)
	}
	ecdhPrivate, err := ecdh.P256().NewPrivateKey(privateBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid vapid private key", ErrInvalidConfig)
	}
	publicBytes := ecdhPrivate.PublicKey().Bytes()
	if strings.TrimSpace(cfg.VAPIDPublicKey) != "" {
		provided, err := decodeBase64URL(cfg.VAPIDPublicKey)
		if err != nil || !bytes.Equal(provided, publicBytes) {
			return nil, fmt.Errorf("%w: vapid public key does not match private key", ErrInvalidConfig)
		}
	}
	x, y := elliptic.Unmarshal(elliptic.P256(), publicBytes)
	if x == nil || y == nil {
		return nil, fmt.Errorf("%w: invalid vapid public key", ErrInvalidConfig)
	}
	privateKey := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y},
		D:         new(big.Int).SetBytes(privateBytes),
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 12 * time.Hour
	}
	urgency := strings.ToLower(strings.TrimSpace(cfg.Urgency))
	switch urgency {
	case "", "very-low", "low", "normal", "high":
	default:
		return nil, fmt.Errorf("%w: urgency must be very-low/low/normal/high", ErrInvalidConfig)
	}
	if len(cfg.Topic) > 32 {
		return nil, fmt.Errorf("%w: topic must be at most 32 chars", ErrInvalidConfig)
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("%w: max retries must not be negative", ErrInvalidConfig)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	networkPolicy := cfg.BlockPrivateNetworks || len(cfg.AllowedHosts) > 0
	if networkPolicy && cfg.HTTPClient != nil {
		return nil, fmt.Errorf("%w: network policy cannot be combined with a custom HTTPClient", ErrInvalidConfig)
	}
	client := cfg.HTTPClient
	if client == nil {
		transport := http.DefaultTransport
		if networkPolicy {
			transport = httpclient.SafeTransportWithPolicy(cfg.Timeout, httpclient.OutboundPolicy{
				BlockPrivateNetworks: cfg.BlockPrivateNetworks, AllowedHosts: cfg.AllowedHosts, OnBlocked: cfg.OnBlocked,
			})
		}
		client = &http.Client{Timeout: cfg.Timeout, Transport: transport}
	}
	return &Sender{
		privateKey: privateKey,
		publicKey:  publicBytes,
		subject:    strings.TrimSpace(cfg.Subject),
		ttl:        cfg.TTL,
		urgency:    urgency,
		topic:      strings.TrimSpace(cfg.Topic),
		client:     client,
		maxRetries: cfg.MaxRetries,
		backoff:    cfg.RetryBackoff,
		now:        cfg.Now,
		metrics:    cfg.Metrics,
		tokens:     map[string]vapidToken{},
	}, nil
}

// SendNotification 序列化常用通知结构并发送。
func (s *Sender) SendNotification(ctx context.Context, subscription Subscription, notification Notification) (Result, error) {
	payload, err := json.Marshal(notification)
	if err != nil {
		return Result{}, fmt.Errorf("webpush: marshal notification: %w", err)
	}
	return s.Send(ctx, subscription, payload)
}

// Send 加密 payload 并投递到订阅端点。
func (s *Sender) Send(ctx context.Context, subscription Subscription, payload []byte) (result Result, err error) {
	started := time.Now()
	defer func() {
		s.metrics.RecordWebPush(time.Since(started), err)
		if err != nil {
			reason := "error"
			switch {
			case errors.Is(err, ErrInvalidSubscription):
				reason = "subscription"
			case errors.Is(err, context.Canceled):
				reason = "canceled"
			case errors.Is(err, context.DeadlineExceeded):
				reason = "timeout"
			}
			s.metrics.RecordWebPushError(reason)
		}
	}()
	endpoint, err := url.Parse(strings.TrimSpace(subscription.Endpoint))
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" {
		return Result{}, fmt.Errorf("%w: endpoint must be https", ErrInvalidSubscription)
	}
	uaPublic, authSecret, err := parseSubscription(subscription)
	if err != nil {
		return Result{}, err
	}
	body, err := encryptPayload(uaPublic, authSecret, payload)
	if err != nil {
		return Result{}, err
	}
	origin := endpoint.Scheme + "://" + endpoint.Host
	token, err := s.vapidToken(origin)
	if err != nil {
		return Result{}, err
	}
	headers := map[string]string{
		"Authorization":    "vapid t=" + token + ", k=" + base64.RawURLEncoding.EncodeToString(s.publicKey),
		"Content-Encoding": "aes128gcm",
		"Content-Type":     "application/octet-stream",
		"TTL":              strconv.FormatInt(int64(s.ttl.Seconds()), 10),
	}
	if s.urgency != "" {
		headers["Urgency"] = s.urgency
	}
	if s.topic != "" {
		headers["Topic"] = s.topic
	}

	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
		if err != nil {
			return Result{}, fmt.Errorf("webpush: build request: %w", err)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = &Error{Message: err.Error()}
			if attempt < s.maxRetries && s.wait(ctx, attempt) {
				continue
			}
			return Result{}, lastErr
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if readErr != nil {
			return Result{}, &Error{Status: resp.StatusCode, Message: readErr.Error()}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return Result{
				Status:    resp.StatusCode,
				MessageID: resp.Header.Get("Location"),
				Provider:  "webpush",
			}, nil
		}
		lastErr = &Error{Status: resp.StatusCode, Message: strings.TrimSpace(string(respBody))}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < s.maxRetries {
			if s.wait(ctx, attempt) {
				continue
			}
		}
		return Result{}, lastErr
	}
	return Result{}, lastErr
}

func (s *Sender) vapidToken(origin string) (string, error) {
	now := s.now().UTC()
	s.mu.Lock()
	if token, ok := s.tokens[origin]; ok && now.Before(token.expires) {
		s.mu.Unlock()
		return token.value, nil
	}
	s.mu.Unlock()

	expires := now.Add(12 * time.Hour)
	header := map[string]any{"typ": "JWT", "alg": "ES256"}
	claims := map[string]any{"aud": origin, "exp": expires.Unix(), "sub": s.subject}
	headerJSON, _ := json.Marshal(header)
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, v, err := ecdsa.Sign(rand.Reader, s.privateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("webpush: sign vapid token: %w", err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	v.FillBytes(signature[32:])
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)

	s.mu.Lock()
	if s.tokens == nil {
		s.tokens = map[string]vapidToken{}
	}
	s.tokens[origin] = vapidToken{value: token, expires: expires.Add(-5 * time.Minute)}
	s.mu.Unlock()
	return token, nil
}

func (s *Sender) wait(ctx context.Context, attempt int) bool {
	delay := s.backoff
	for i := 0; i < attempt; i++ {
		delay *= 2
		if delay > 5*time.Second {
			delay = 5 * time.Second
			break
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func parseSubscription(sub Subscription) (*ecdh.PublicKey, []byte, error) {
	p256dh, err := decodeBase64URL(sub.P256DH)
	if err != nil || len(p256dh) != 65 {
		return nil, nil, fmt.Errorf("%w: invalid p256dh", ErrInvalidSubscription)
	}
	uaPublic, err := ecdh.P256().NewPublicKey(p256dh)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: invalid p256dh point", ErrInvalidSubscription)
	}
	auth, err := decodeBase64URL(sub.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, fmt.Errorf("%w: invalid auth secret", ErrInvalidSubscription)
	}
	return uaPublic, auth, nil
}

func encryptPayload(uaPublic *ecdh.PublicKey, authSecret, payload []byte) ([]byte, error) {
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("webpush: generate ephemeral key: %w", err)
	}
	shared, err := ephemeral.ECDH(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("webpush: ecdh: %w", err)
	}
	asPublic := ephemeral.PublicKey().Bytes()
	prkKey := hkdf.Extract(sha256.New, shared, authSecret)
	info := append([]byte("WebPush: info\x00"), uaPublic.Bytes()...)
	info = append(info, asPublic...)
	ikm, err := hkdfExpand(prkKey, info, 32)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("webpush: salt: %w", err)
	}
	prk := hkdf.Extract(sha256.New, ikm, salt)
	cek, err := hkdfExpand(prk, []byte("Content-Encoding: aes128gcm\x00"), 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdfExpand(prk, []byte("Content-Encoding: nonce\x00"), 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, fmt.Errorf("webpush: aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("webpush: gcm: %w", err)
	}
	record := append(append([]byte{}, payload...), 0x02)
	sealed := gcm.Seal(nil, nonce, record, nil)

	rs := uint32(4096)
	body := make([]byte, 0, 16+4+1+len(asPublic)+len(sealed))
	body = append(body, salt...)
	var rsBytes [4]byte
	binary.BigEndian.PutUint32(rsBytes[:], rs)
	body = append(body, rsBytes[:]...)
	body = append(body, byte(len(asPublic)))
	body = append(body, asPublic...)
	body = append(body, sealed...)
	if len(body) > 4096 {
		return nil, fmt.Errorf("%w: encrypted body %d bytes", ErrTooLarge, len(body))
	}
	return body, nil
}

func hkdfExpand(secret, info []byte, length int) ([]byte, error) {
	reader := hkdf.Expand(sha256.New, secret, info)
	out := make([]byte, length)
	if _, err := io.ReadFull(reader, out); err != nil {
		return nil, fmt.Errorf("webpush: hkdf: %w", err)
	}
	return out, nil
}

func decodeBase64URL(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	encodings := []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding,
		base64.RawStdEncoding, base64.StdEncoding,
	}
	for _, encoding := range encodings {
		decoded, err := encoding.DecodeString(value)
		if err == nil {
			return decoded, nil
		}
	}
	return nil, errors.New("invalid base64url")
}

func validSubject(subject string) bool {
	subject = strings.TrimSpace(subject)
	if strings.HasPrefix(subject, "mailto:") {
		return len(subject) > len("mailto:")
	}
	u, err := url.Parse(subject)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
