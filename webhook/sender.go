package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	httpclient "github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/internal/retryafter"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/uuid"
)

// ErrRejected 表示接收方以非 2xx 明确拒绝投递。
var ErrRejected = errors.New("webhook: delivery rejected")

// SenderConfig 配置出站 Webhook 发送器。
type SenderConfig struct {
	URL          string
	Secret       string            // 非空时添加时间戳与 HMAC-SHA256 签名头
	ContentType  string            // 默认 application/json
	Headers      map[string]string // 额外请求头
	Timeout      time.Duration     // 默认 10s
	MaxRetries   int               // 5xx/429/网络错误重试次数，默认 2
	RetryBackoff time.Duration     // 默认 200ms，指数增长
	HTTPClient   *http.Client
	UserAgent    string
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址，
	// 用于用户可控 webhook URL 的 SSRF 防护；与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	// AllowedHosts 非空时只允许目标 host；支持 example.com 与 *.example.com。
	AllowedHosts []string
	// OnBlocked 接收 SSRF/白名单拒绝回调，可用于安全事件。
	OnBlocked func(host, reason string)
	Metrics   *metrics.Metrics

	SignatureHeader string // 默认 X-Webhook-Signature
	TimestampHeader string // 默认 X-Webhook-Timestamp
	IDHeader        string // 默认 X-Webhook-ID

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

// Sender 是并发安全的出站 Webhook 发送器。
type Sender struct {
	url             string
	secret          string
	contentType     string
	headers         map[string]string
	client          *http.Client
	maxRetries      int
	retryBackoff    time.Duration
	metrics         *metrics.Metrics
	userAgent       string
	signatureHeader string
	timestampHeader string
	idHeader        string
	now             func() time.Time
}

// Delivery 是一次成功投递的结果。
type Delivery struct {
	ID        string
	Timestamp time.Time
	Status    int
	Attempts  int
}

// DeliveryError 是投递失败结果；Status=0 表示网络错误。
type DeliveryError struct {
	DeliveryID string
	Status     int
	Body       string
	Attempts   int
	Err        error
}

func (e *DeliveryError) Error() string {
	if e == nil {
		return "webhook: delivery error"
	}
	if e.Err != nil {
		return fmt.Sprintf("webhook: deliver %s: %v", e.DeliveryID, e.Err)
	}
	return fmt.Sprintf("webhook: deliver %s rejected with status %d: %s", e.DeliveryID, e.Status, e.Body)
}

// Unwrap 让 errors.Is(err, ErrRejected) 对 HTTP 拒绝成立，并保留底层网络错误。
func (e *DeliveryError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Err != nil {
		return e.Err
	}
	return ErrRejected
}

// NewSender 创建出站 Webhook 发送器。
func NewSender(cfg SenderConfig) (*Sender, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webhook: invalid sender url %q", cfg.URL)
	}
	if err := (httpclient.OutboundPolicy{BlockPrivateNetworks: cfg.BlockPrivateNetworks, AllowedHosts: cfg.AllowedHosts}).Validate(); err != nil {
		return nil, err
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("webhook: max retries must not be negative")
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	contentType := cfg.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		return nil, fmt.Errorf("webhook: invalid content type %q", contentType)
	}
	if cfg.SignatureHeader == "" {
		cfg.SignatureHeader = "X-Webhook-Signature"
	}
	if cfg.TimestampHeader == "" {
		cfg.TimestampHeader = "X-Webhook-Timestamp"
	}
	if cfg.IDHeader == "" {
		cfg.IDHeader = "X-Webhook-ID"
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "RapidGo-Webhook"
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	networkPolicy := cfg.BlockPrivateNetworks || len(cfg.AllowedHosts) > 0
	if networkPolicy && cfg.HTTPClient != nil {
		return nil, errors.New("webhook: network policy cannot be combined with a custom HTTPClient")
	}
	if len(cfg.AllowedHosts) > 0 && !hostAllowed(u.Hostname(), cfg.AllowedHosts) {
		return nil, fmt.Errorf("webhook: host %q is not allowlisted", u.Hostname())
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
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			headers[k] = v
		}
	}
	return &Sender{
		url:             rawURL,
		secret:          cfg.Secret,
		contentType:     contentType,
		headers:         headers,
		client:          client,
		maxRetries:      cfg.MaxRetries,
		retryBackoff:    cfg.RetryBackoff,
		metrics:         cfg.Metrics,
		userAgent:       cfg.UserAgent,
		signatureHeader: cfg.SignatureHeader,
		timestampHeader: cfg.TimestampHeader,
		idHeader:        cfg.IDHeader,
		now:             cfg.Now,
	}, nil
}

// SendJSON 序列化 v 并投递；签名与请求 ID 对重试保持不变。
func hostAllowed(host string, allowed []string) bool {
	return httpclient.OutboundPolicy{AllowedHosts: allowed}.AllowsHost(host)
}

func (s *Sender) SendJSON(ctx context.Context, v any) (Delivery, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return Delivery{}, fmt.Errorf("webhook: marshal payload: %w", err)
	}
	return s.SendBytes(ctx, body)
}

// SendBytes 投递原始请求体。5xx/429/网络错误按指数退避重试，4xx 不重试。
func (s *Sender) SendBytes(ctx context.Context, body []byte) (result Delivery, err error) {
	started := time.Now()
	defer func() { s.metrics.RecordWebhook(time.Since(started), result.Attempts, err) }()
	if body == nil {
		body = []byte{}
	}
	id := uuid.NewString()
	now := s.now().UTC()
	timestamp := strconv.FormatInt(now.Unix(), 10)
	delivery := Delivery{ID: id, Timestamp: now}
	var lastErr error
	for attempt := 1; attempt <= s.maxRetries+1; attempt++ {
		if err := ctx.Err(); err != nil {
			return Delivery{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
		if err != nil {
			return Delivery{}, fmt.Errorf("webhook: build request: %w", err)
		}
		req.Header.Set("Content-Type", s.contentType)
		req.Header.Set("User-Agent", s.userAgent)
		for k, v := range s.headers {
			req.Header.Set(k, v)
		}
		// 幂等 ID 与签名头最后写入，避免被额外 Headers 覆盖。
		req.Header.Set(s.idHeader, id)
		if s.secret != "" {
			req.Header.Set(s.timestampHeader, timestamp)
			req.Header.Set(s.signatureHeader, SignTimestamp(s.secret, timestamp, body))
		}
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = &DeliveryError{DeliveryID: id, Attempts: attempt, Err: err}
			if attempt <= s.maxRetries && s.waitRetry(ctx, attempt-1, 0) {
				continue
			}
			return Delivery{}, lastErr
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = &DeliveryError{DeliveryID: id, Status: resp.StatusCode, Attempts: attempt, Err: readErr}
			if attempt <= s.maxRetries && s.waitRetry(ctx, attempt-1, 0) {
				continue
			}
			return Delivery{}, lastErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			delivery.Status = resp.StatusCode
			delivery.Attempts = attempt
			return delivery, nil
		}
		lastErr = &DeliveryError{
			DeliveryID: id,
			Status:     resp.StatusCode,
			Body:       strings.TrimSpace(string(respBody)),
			Attempts:   attempt,
		}
		if !retryableStatus(resp.StatusCode) || attempt > s.maxRetries {
			return Delivery{}, lastErr
		}
		retryDelay := retryafter.Parse(resp.Header.Get("Retry-After"), time.Now())
		if !s.waitRetry(ctx, attempt-1, retryDelay) {
			if err := ctx.Err(); err != nil {
				return Delivery{}, err
			}
			return Delivery{}, lastErr
		}
	}
	return Delivery{}, lastErr
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func (s *Sender) waitRetry(ctx context.Context, attempt int, override time.Duration) bool {
	delay := override
	if delay <= 0 {
		delay = s.retryBackoff
		for i := 0; i < attempt; i++ {
			delay *= 2
			if delay >= 5*time.Second {
				delay = 5 * time.Second
				break
			}
		}
	}
	if delay > 5*time.Second {
		delay = 5 * time.Second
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
