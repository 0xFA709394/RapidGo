// Package notify 提供聊天/告警 Webhook 通知：Slack、Telegram、Discord、企业微信与钉钉。
// 所有发送器实现 Sender，支持超时、429/5xx 重试与结构化 HTTPError。
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	httpclient "github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/internal/retryafter"
	"github.com/rapidgo/rapidgo/metrics"
)

// Message 是通知内容。Markdown 非空时优先使用 Markdown（各渠道支持程度不同）。
type Message struct {
	Title    string
	Text     string
	Markdown string
}

func (m Message) content() string {
	if strings.TrimSpace(m.Markdown) != "" {
		return m.Markdown
	}
	return m.Text
}

func (m Message) validate() error {
	if strings.TrimSpace(m.content()) == "" {
		return errors.New("notify: message text or markdown required")
	}
	return nil
}

// Sender 发送一条通知。
type Sender interface {
	Send(ctx context.Context, message Message) error
}

// HTTPError 是通知服务返回的 HTTP 错误。
type HTTPError struct {
	Provider string
	Status   int
	Body     string
}

func (e *HTTPError) Error() string {
	if e == nil {
		return "notify: http error"
	}
	return fmt.Sprintf("notify: %s status %d: %s", e.Provider, e.Status, e.Body)
}

type httpOptions struct {
	client  *http.Client
	retries int
	backoff time.Duration
	metrics *metrics.Metrics
}

func newHTTPOptions(client *http.Client, timeout time.Duration, retries int, backoff time.Duration, blockPrivateNetworks bool, allowedHosts []string, onBlocked func(string, string), registry *metrics.Metrics) (httpOptions, error) {
	if err := (httpclient.OutboundPolicy{BlockPrivateNetworks: blockPrivateNetworks, AllowedHosts: allowedHosts}).Validate(); err != nil {
		return httpOptions{}, err
	}
	if retries < 0 {
		return httpOptions{}, errors.New("notify: max retries must not be negative")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	networkPolicy := blockPrivateNetworks || len(allowedHosts) > 0
	if networkPolicy && client != nil {
		return httpOptions{}, errors.New("notify: network policy cannot be combined with a custom HTTPClient")
	}
	if client == nil {
		transport := http.DefaultTransport
		if networkPolicy {
			transport = httpclient.SafeTransportWithPolicy(timeout, httpclient.OutboundPolicy{
				BlockPrivateNetworks: blockPrivateNetworks, AllowedHosts: allowedHosts, OnBlocked: onBlocked,
			})
		}
		client = &http.Client{Timeout: timeout, Transport: transport}
	}
	return httpOptions{client: client, retries: retries, backoff: backoff, metrics: registry}, nil
}

func postJSON(ctx context.Context, provider, target string, opts httpOptions, headers map[string]string, payload any) (err error) {
	started := time.Now()
	defer func() {
		opts.metrics.RecordNotify(provider, time.Since(started), err)
		if err != nil {
			reason := "transport"
			var httpErr *HTTPError
			switch {
			case errors.Is(err, context.Canceled):
				reason = "canceled"
			case errors.Is(err, context.DeadlineExceeded):
				reason = "timeout"
			case errors.As(err, &httpErr):
				switch {
				case httpErr.Status == 429:
					reason = "rate_limited"
				case httpErr.Status >= 500:
					reason = "http_5xx"
				case httpErr.Status >= 400:
					reason = "http_4xx"
				}
			}
			opts.metrics.RecordNotifyError(provider, reason)
		}
	}()
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notify: marshal %s payload: %w", provider, err)
	}
	var lastErr error
	for attempt := 0; attempt <= opts.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("notify: build %s request: %w", provider, err)
		}
		req.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := opts.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("notify: %s request: %w", provider, err)
			if attempt < opts.retries {
				if !wait(ctx, opts.backoff, attempt, 0) {
					return ctx.Err()
				}
				continue
			}
			return lastErr
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("notify: read %s response: %w", provider, readErr)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		lastErr = &HTTPError{Provider: provider, Status: resp.StatusCode, Body: strings.TrimSpace(string(data))}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < opts.retries {
			if !wait(ctx, opts.backoff, attempt, retryafter.Parse(resp.Header.Get("Retry-After"), time.Now())) {
				return ctx.Err()
			}
			continue
		}
		return lastErr
	}
	return lastErr
}

func wait(ctx context.Context, base time.Duration, attempt int, override time.Duration) bool {
	delay := override
	if delay <= 0 {
		delay = base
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

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
