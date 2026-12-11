package sms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/rapidgo/rapidgo/metrics"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	httpclient "github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/internal/retryafter"
)

// WebhookConfig 配置通用短信网关。网关接收 JSON：
//
//	{"to":"+8613800138000","sign_name":"...","template":"...","params":{},"content":"...","request_id":"..."}
//
// 返回 2xx 视为成功，可从响应头 X-Message-ID 或 JSON {"message_id":"..."} 取消息 ID。
type WebhookConfig struct {
	URL          string
	Secret       string            // 非空时对 timestamp+"\n"+body 做 HMAC-SHA256 十六进制签名
	Headers      map[string]string // 额外请求头
	Timeout      time.Duration     // 单次请求超时，默认 5s
	MaxRetries   int               // 可重试失败后的重试次数，默认 2
	RetryBackoff time.Duration     // 首次重试等待，默认 200ms，指数增长
	Client       *http.Client
	// BlockPrivateNetworks 禁止默认 Client 访问回环/私网/链路本地/CGNAT 地址，
	// 用于用户可控短信网关 URL 的 SSRF 防护；与自定义 Client 互斥。
	BlockPrivateNetworks bool
	// AllowedHosts 非空时只允许目标 host；支持 example.com 与 *.example.com。
	AllowedHosts []string
	// OnBlocked 接收 SSRF/白名单拒绝回调。
	OnBlocked func(host, reason string)
	Metrics   *metrics.Metrics

	TimestampHeader string // 默认 X-SMS-Timestamp
	SignatureHeader string // 默认 X-SMS-Signature
}

// WebhookSender 通过 HTTP 网关发送短信，便于对接自建短信服务或云厂商代理。
type WebhookSender struct {
	url             string
	secret          string
	headers         map[string]string
	client          *http.Client
	maxRetries      int
	retryBackoff    time.Duration
	timestampHeader string
	signatureHeader string
	metrics         *metrics.Metrics
}

// NewWebhookSender 创建 Webhook 发送器。
func NewWebhookSender(cfg WebhookConfig) (*WebhookSender, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		return nil, fmt.Errorf("sms: webhook url required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("sms: invalid webhook url %q", raw)
	}
	if err := (httpclient.OutboundPolicy{BlockPrivateNetworks: cfg.BlockPrivateNetworks, AllowedHosts: cfg.AllowedHosts}).Validate(); err != nil {
		return nil, err
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("sms: max retries must not be negative")
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	if len(cfg.AllowedHosts) > 0 &&
		!(httpclient.OutboundPolicy{AllowedHosts: cfg.AllowedHosts}).AllowsHost(u.Hostname()) {
		return nil, fmt.Errorf("sms: host %q is not allowlisted", u.Hostname())
	}
	networkPolicy := cfg.BlockPrivateNetworks || len(cfg.AllowedHosts) > 0
	if networkPolicy && cfg.Client != nil {
		return nil, fmt.Errorf("sms: network policy cannot be combined with a custom Client")
	}
	if cfg.Client == nil {
		transport := http.DefaultTransport
		if networkPolicy {
			transport = httpclient.SafeTransportWithPolicy(cfg.Timeout, httpclient.OutboundPolicy{
				BlockPrivateNetworks: cfg.BlockPrivateNetworks, AllowedHosts: cfg.AllowedHosts, OnBlocked: cfg.OnBlocked,
			})
		}
		cfg.Client = &http.Client{Timeout: cfg.Timeout, Transport: transport}
	}
	if cfg.TimestampHeader == "" {
		cfg.TimestampHeader = "X-SMS-Timestamp"
	}
	if cfg.SignatureHeader == "" {
		cfg.SignatureHeader = "X-SMS-Signature"
	}
	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) == "" {
			continue
		}
		headers[k] = v
	}
	return &WebhookSender{
		url:             raw,
		secret:          cfg.Secret,
		headers:         headers,
		client:          cfg.Client,
		maxRetries:      cfg.MaxRetries,
		retryBackoff:    cfg.RetryBackoff,
		timestampHeader: cfg.TimestampHeader,
		signatureHeader: cfg.SignatureHeader,
		metrics:         cfg.Metrics,
	}, nil
}

// Send 发送短信；5xx、429 与网络错误按指数退避重试。
func (s *WebhookSender) Send(ctx context.Context, msg Message) (result Result, err error) {
	started := time.Now()
	defer func() {
		s.metrics.RecordSMS("webhook", time.Since(started), err)
		if err != nil {
			reason := "transport"
			var providerErr *ProviderError
			switch {
			case errors.Is(err, context.Canceled):
				reason = "canceled"
			case errors.Is(err, context.DeadlineExceeded):
				reason = "timeout"
			case errors.As(err, &providerErr):
				switch {
				case providerErr.Status == http.StatusTooManyRequests:
					reason = "rate_limited"
				case providerErr.Status >= 500:
					reason = "http_5xx"
				case providerErr.Status >= 400:
					reason = "http_4xx"
				}
			}
			s.metrics.RecordSMSError("webhook", reason)
		}
	}()
	prepared, err := prepareMessage(msg, "", "")
	if err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(prepared)
	if err != nil {
		return Result{}, fmt.Errorf("sms: marshal webhook body: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
		if err != nil {
			return Result{}, fmt.Errorf("sms: build webhook request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		for k, v := range s.headers {
			req.Header.Set(k, v)
		}
		if prepared.RequestID != "" {
			req.Header.Set("X-Request-ID", prepared.RequestID)
		}
		if s.secret != "" {
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			req.Header.Set(s.timestampHeader, ts)
			req.Header.Set(s.signatureHeader, signWebhook(s.secret, ts, body))
		}

		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = err
			if attempt < s.maxRetries && !sleepRetry(ctx, s.retryBackoff, attempt, 0) {
				return Result{}, ctx.Err()
			}
			continue
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("sms: read webhook response: %w", readErr)
			if attempt < s.maxRetries && !sleepRetry(ctx, s.retryBackoff, attempt, 0) {
				return Result{}, ctx.Err()
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return Result{
				MessageID: webhookMessageID(resp, respBody),
				RequestID: prepared.RequestID,
				Provider:  "webhook",
			}, nil
		}
		lastErr = &ProviderError{
			Provider: "webhook",
			Code:     strconv.Itoa(resp.StatusCode),
			Message:  strings.TrimSpace(string(respBody)),
			Status:   resp.StatusCode,
		}
		if !retryableStatus(resp.StatusCode) || attempt == s.maxRetries {
			return Result{}, lastErr
		}
		if !sleepRetry(ctx, s.retryBackoff, attempt, retryafter.Parse(resp.Header.Get("Retry-After"), time.Now())) {
			return Result{}, ctx.Err()
		}
	}
	return Result{}, lastErr
}

func webhookMessageID(resp *http.Response, body []byte) string {
	if id := strings.TrimSpace(resp.Header.Get("X-Message-ID")); id != "" {
		return id
	}
	var payload struct {
		MessageID string `json:"message_id"`
		BizID     string `json:"biz_id"`
	}
	if json.Unmarshal(body, &payload) == nil {
		if payload.MessageID != "" {
			return payload.MessageID
		}
		return payload.BizID
	}
	return ""
}

func signWebhook(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func retryableStatus(code int) bool { return code == http.StatusTooManyRequests || code >= 500 }

// sleepRetry 等待指数退避；ctx 取消时返回 false。
func sleepRetry(ctx context.Context, base time.Duration, attempt int, override time.Duration) bool {
	d := override
	if d <= 0 {
		d = base
		for i := 0; i < attempt; i++ {
			d *= 2
			if d >= 5*time.Second {
				d = 5 * time.Second
				break
			}
		}
	}
	if d > 5*time.Second {
		d = 5 * time.Second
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
