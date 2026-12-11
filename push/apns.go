package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultAPNsEndpoint = "https://api.push.apple.com"
	apnsPayloadLimit    = 4096
	apnsTokenTTL        = 50 * time.Minute
)

// APNsConfig 配置 Apple Push Notification service 直连发送器。
type APNsConfig struct {
	KeyID          string // Apple 开发者后台的 Key ID
	TeamID         string // Apple Developer Team ID
	Topic          string // Bundle ID / APNs topic
	PrivateKeyPEM  string // .p8 私钥内容
	PrivateKeyFile string // 或 .p8 文件路径

	Endpoint string // 默认 https://api.push.apple.com；沙箱用 https://api.sandbox.push.apple.com

	HTTPClient   *http.Client
	Timeout      time.Duration
	MaxRetries   int           // 429/5xx/网络错误重试，默认 0
	RetryBackoff time.Duration // 默认 200ms

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

// APNsSender 使用基于 token 的 APNs HTTP/2 认证。
type APNsSender struct {
	keyID      string
	teamID     string
	topic      string
	privateKey *ecdsa.PrivateKey
	endpoint   string
	client     *http.Client
	maxRetries int
	backoff    time.Duration
	now        func() time.Time

	mu          sync.Mutex
	cachedToken string
	tokenExpiry time.Time
}

var _ Sender = (*APNsSender)(nil)

// NewAPNs 创建 APNs 发送器。
func NewAPNs(cfg APNsConfig) (*APNsSender, error) {
	if strings.TrimSpace(cfg.KeyID) == "" {
		return nil, fmt.Errorf("%w: apns key id required", ErrInvalidConfig)
	}
	if strings.TrimSpace(cfg.TeamID) == "" {
		return nil, fmt.Errorf("%w: apns team id required", ErrInvalidConfig)
	}
	if strings.TrimSpace(cfg.Topic) == "" {
		return nil, fmt.Errorf("%w: apns topic required", ErrInvalidConfig)
	}
	if (strings.TrimSpace(cfg.PrivateKeyPEM) == "") == (strings.TrimSpace(cfg.PrivateKeyFile) == "") {
		return nil, fmt.Errorf("%w: provide private key pem or file, not both", ErrInvalidConfig)
	}
	keyPEM := cfg.PrivateKeyPEM
	if keyPEM == "" {
		data, err := os.ReadFile(cfg.PrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read apns private key: %v", ErrInvalidConfig, err)
		}
		keyPEM = string(data)
	}
	key, err := parseECPrivateKey(keyPEM)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = defaultAPNsEndpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%w: apns endpoint must be https: %q", ErrInvalidConfig, endpoint)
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
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &APNsSender{
		keyID:      cfg.KeyID,
		teamID:     cfg.TeamID,
		topic:      cfg.Topic,
		privateKey: key,
		endpoint:   strings.TrimRight(endpoint, "/"),
		client:     client,
		maxRetries: cfg.MaxRetries,
		backoff:    cfg.RetryBackoff,
		now:        cfg.Now,
	}, nil
}

func parseECPrivateKey(raw string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("%w: apns private key is not PEM", ErrInvalidConfig)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: parse apns private key: %v", ErrInvalidConfig, err)
	}
	ecKey, ok := key.(*ecdsa.PrivateKey)
	if !ok || ecKey.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: apns private key must be ECDSA P-256", ErrInvalidConfig)
	}
	return ecKey, nil
}

// Send 发送一条 APNs 推送。仅支持 Token 目标（Topic 为 Bundle ID 配置项）。
func (s *APNsSender) Send(ctx context.Context, msg Message) (Result, error) {
	prepared, err := normalizeAPNsMessage(msg)
	if err != nil {
		return Result{}, err
	}
	body, err := buildAPNsPayload(prepared)
	if err != nil {
		return Result{}, err
	}
	pushType := "alert"
	priority := "5"
	if prepared.Title != "" || prepared.Body != "" {
		if prepared.HighPriority {
			priority = "10"
		}
	} else {
		pushType = "background"
	}
	authRetried := false
	attempt := 0
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}
		token, err := s.providerToken()
		if err != nil {
			return Result{}, err
		}
		requestURL := s.endpoint + "/3/device/" + url.PathEscape(prepared.Token)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
		if err != nil {
			return Result{}, fmt.Errorf("push: build apns request: %w", err)
		}
		req.Header.Set("Authorization", "bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("apns-topic", s.topic)
		req.Header.Set("apns-push-type", pushType)
		req.Header.Set("apns-priority", priority)
		resp, err := s.client.Do(req)
		if err != nil {
			if attempt < s.maxRetries && s.wait(ctx, attempt) {
				attempt++
				continue
			}
			return Result{}, &ProviderError{Provider: "apns", Message: err.Error()}
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return Result{}, &ProviderError{Provider: "apns", Status: resp.StatusCode, Message: readErr.Error()}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return Result{MessageID: resp.Header.Get("apns-id"), Provider: "apns"}, nil
		}
		reason := apnsReason(respBody, resp.StatusCode)
		if resp.StatusCode == http.StatusForbidden && reason == "ExpiredProviderToken" && !authRetried {
			authRetried = true
			s.invalidateToken()
			continue
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < s.maxRetries {
			if s.wait(ctx, attempt) {
				attempt++
				continue
			}
		}
		return Result{}, &ProviderError{Provider: "apns", Status: resp.StatusCode, Code: reason, Message: reason}
	}
}

func normalizeAPNsMessage(msg Message) (Message, error) {
	msg.Token = strings.TrimSpace(msg.Token)
	msg.Topic = strings.TrimSpace(msg.Topic)
	if msg.Topic != "" {
		return Message{}, fmt.Errorf("%w: apns uses token target, topic is configured on sender", ErrInvalidMessage)
	}
	if msg.Token == "" {
		return Message{}, fmt.Errorf("%w: apns device token required", ErrInvalidMessage)
	}
	if len(msg.Token) > 4096 {
		return Message{}, fmt.Errorf("%w: apns token too long", ErrInvalidMessage)
	}
	if msg.Title == "" && msg.Body == "" && len(msg.Data) == 0 {
		return Message{}, fmt.Errorf("%w: title, body or data required", ErrInvalidMessage)
	}
	if msg.Badge != nil && *msg.Badge < 0 {
		return Message{}, fmt.Errorf("%w: badge must not be negative", ErrInvalidMessage)
	}
	for key := range msg.Data {
		if strings.TrimSpace(key) == "" {
			return Message{}, fmt.Errorf("%w: empty data key", ErrInvalidMessage)
		}
		if key == "aps" {
			return Message{}, fmt.Errorf("%w: data key aps is reserved", ErrInvalidMessage)
		}
	}
	return msg, nil
}

func buildAPNsPayload(msg Message) ([]byte, error) {
	aps := map[string]any{}
	alert := map[string]any{}
	if msg.Title != "" {
		alert["title"] = msg.Title
	}
	if msg.Body != "" {
		alert["body"] = msg.Body
	}
	if len(alert) > 0 {
		aps["alert"] = alert
	}
	if msg.Sound != "" {
		aps["sound"] = msg.Sound
	}
	if msg.Badge != nil {
		aps["badge"] = *msg.Badge
	}
	if msg.ImageURL != "" {
		aps["mutable-content"] = 1
	}
	if msg.Title == "" && msg.Body == "" {
		// 纯数据/后台消息必须声明 content-available。
		aps["content-available"] = 1
	}
	payload := map[string]any{"aps": aps}
	for key, value := range msg.Data {
		payload[key] = value
	}
	if msg.ImageURL != "" {
		payload["image"] = msg.ImageURL
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("push: marshal apns payload: %w", err)
	}
	if len(body) > apnsPayloadLimit {
		return nil, fmt.Errorf("%w: %d bytes (max %d)", ErrMessageTooLarge, len(body), apnsPayloadLimit)
	}
	return body, nil
}

func (s *APNsSender) providerToken() (string, error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedToken != "" && now.Before(s.tokenExpiry) {
		return s.cachedToken, nil
	}
	header := map[string]any{"alg": "ES256", "kid": s.keyID}
	claims := map[string]any{"iss": s.teamID, "iat": now.Unix()}
	headerJSON, _ := json.Marshal(header)
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, v, err := ecdsa.Sign(rand.Reader, s.privateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("push: sign apns token: %w", err)
	}
	signature := make([]byte, 64)
	fillBigEndian(signature[:32], r)
	fillBigEndian(signature[32:], v)
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
	s.cachedToken = token
	s.tokenExpiry = now.Add(apnsTokenTTL)
	return token, nil
}

func fillBigEndian(dst []byte, value *big.Int) {
	value.FillBytes(dst)
}

func (s *APNsSender) invalidateToken() {
	s.mu.Lock()
	s.cachedToken = ""
	s.tokenExpiry = time.Time{}
	s.mu.Unlock()
}

func (s *APNsSender) wait(ctx context.Context, attempt int) bool {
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

func apnsReason(body []byte, status int) string {
	var payload struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &payload); err == nil && payload.Reason != "" {
		return payload.Reason
	}
	if text := strings.TrimSpace(string(body)); text != "" {
		if len(text) > 128 {
			text = text[:128]
		}
		return text
	}
	return strconv.Itoa(status)
}
