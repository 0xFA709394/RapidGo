// Package stripe 提供 Stripe 支付核心 API：PaymentIntent 创建/查询/确认/捕获/取消、
// 退款与 Webhook 签名验证。
package stripe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrInvalidConfig = errors.New("stripe: invalid config")

// APIError 是 Stripe API 返回的业务错误。
type APIError struct {
	Status  int
	Type    string
	Code    string
	Param   string
	Message string
}

func (e *APIError) Error() string {
	if e == nil {
		return "stripe: api error"
	}
	return fmt.Sprintf("stripe: %s (%s, %d): %s", e.Message, e.Code, e.Status, e.Type)
}

// Config 配置 Stripe 客户端。
type Config struct {
	SecretKey     string
	WebhookSecret string
	Endpoint      string // 默认 https://api.stripe.com/v1
	APIVersion    string // 可选 Stripe-Version
	HTTPClient    *http.Client
	Timeout       time.Duration
	MaxRetries    int
	RetryBackoff  time.Duration
}

// Client 是并发安全的 Stripe API 客户端。
type Client struct {
	secretKey     string
	webhookSecret string
	endpoint      *url.URL
	apiVersion    string
	client        *http.Client
	retries       int
	backoff       time.Duration
}

// New 创建 Stripe 客户端。
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, fmt.Errorf("%w: secret key required", ErrInvalidConfig)
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.stripe.com/v1"
	}
	base, err := url.Parse(endpoint)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("%w: invalid endpoint %q", ErrInvalidConfig, endpoint)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("%w: max retries must not be negative", ErrInvalidConfig)
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 300 * time.Millisecond
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &Client{
		secretKey: cfg.SecretKey, webhookSecret: cfg.WebhookSecret,
		endpoint: base, apiVersion: strings.TrimSpace(cfg.APIVersion),
		client: client, retries: cfg.MaxRetries, backoff: cfg.RetryBackoff,
	}, nil
}

// PaymentIntent 是常用 PaymentIntent 字段。
type PaymentIntent struct {
	ID               string            `json:"id"`
	Amount           int64             `json:"amount"`
	AmountCapturable int64             `json:"amount_capturable"`
	AmountReceived   int64             `json:"amount_received"`
	Currency         string            `json:"currency"`
	Status           string            `json:"status"`
	ClientSecret     string            `json:"client_secret"`
	Customer         string            `json:"customer"`
	Description      string            `json:"description"`
	CaptureMethod    string            `json:"capture_method"`
	PaymentMethod    string            `json:"payment_method"`
	ReceiptEmail     string            `json:"receipt_email"`
	Created          int64             `json:"created"`
	Livemode         bool              `json:"livemode"`
	Metadata         map[string]string `json:"metadata"`
	Raw              json.RawMessage   `json:"-"`
}

// PaymentIntentParams 是创建 PaymentIntent 参数（金额单位：最小货币单位）。
type PaymentIntentParams struct {
	Amount                  int64
	Currency                string
	Customer                string
	Description             string
	PaymentMethod           string
	ReceiptEmail            string
	Confirm                 bool
	CaptureMethod           string // automatic / manual
	AutomaticPaymentMethods bool
	Metadata                map[string]string
	IdempotencyKey          string
}

// CreatePaymentIntent 创建 PaymentIntent。
func (c *Client) CreatePaymentIntent(ctx context.Context, params PaymentIntentParams) (*PaymentIntent, error) {
	if params.Amount <= 0 {
		return nil, errors.New("stripe: amount must be positive")
	}
	if strings.TrimSpace(params.Currency) == "" {
		return nil, errors.New("stripe: currency required")
	}
	form := url.Values{}
	form.Set("amount", strconv.FormatInt(params.Amount, 10))
	form.Set("currency", strings.ToLower(strings.TrimSpace(params.Currency)))
	if params.Customer != "" {
		form.Set("customer", params.Customer)
	}
	if params.Description != "" {
		form.Set("description", params.Description)
	}
	if params.PaymentMethod != "" {
		form.Set("payment_method", params.PaymentMethod)
	}
	if params.ReceiptEmail != "" {
		form.Set("receipt_email", params.ReceiptEmail)
	}
	if params.Confirm {
		form.Set("confirm", "true")
	}
	if params.CaptureMethod != "" {
		form.Set("capture_method", params.CaptureMethod)
	}
	if params.AutomaticPaymentMethods {
		form.Set("automatic_payment_methods[enabled]", "true")
	}
	addMetadata(form, "metadata", params.Metadata)
	var intent PaymentIntent
	if err := c.do(ctx, http.MethodPost, "/payment_intents", form, params.IdempotencyKey, &intent); err != nil {
		return nil, err
	}
	return &intent, nil
}

// RetrievePaymentIntent 查询 PaymentIntent。
func (c *Client) RetrievePaymentIntent(ctx context.Context, id string) (*PaymentIntent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("stripe: payment intent id required")
	}
	var intent PaymentIntent
	if err := c.do(ctx, http.MethodGet, "/payment_intents/"+url.PathEscape(id), nil, "", &intent); err != nil {
		return nil, err
	}
	return &intent, nil
}

// ConfirmPaymentIntent 确认 PaymentIntent。
func (c *Client) ConfirmPaymentIntent(ctx context.Context, id, paymentMethod, idempotencyKey string) (*PaymentIntent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("stripe: payment intent id required")
	}
	form := url.Values{}
	if paymentMethod != "" {
		form.Set("payment_method", paymentMethod)
	}
	var intent PaymentIntent
	if err := c.do(ctx, http.MethodPost, "/payment_intents/"+url.PathEscape(id)+"/confirm", form, idempotencyKey, &intent); err != nil {
		return nil, err
	}
	return &intent, nil
}

// CapturePaymentIntent 捕获已授权的 PaymentIntent；amount 为 0 时捕获全部。
func (c *Client) CapturePaymentIntent(ctx context.Context, id string, amount int64, idempotencyKey string) (*PaymentIntent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("stripe: payment intent id required")
	}
	form := url.Values{}
	if amount > 0 {
		form.Set("amount_to_capture", strconv.FormatInt(amount, 10))
	}
	var intent PaymentIntent
	if err := c.do(ctx, http.MethodPost, "/payment_intents/"+url.PathEscape(id)+"/capture", form, idempotencyKey, &intent); err != nil {
		return nil, err
	}
	return &intent, nil
}

// CancelPaymentIntent 取消 PaymentIntent。
func (c *Client) CancelPaymentIntent(ctx context.Context, id, idempotencyKey string) (*PaymentIntent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("stripe: payment intent id required")
	}
	var intent PaymentIntent
	if err := c.do(ctx, http.MethodPost, "/payment_intents/"+url.PathEscape(id)+"/cancel", nil, idempotencyKey, &intent); err != nil {
		return nil, err
	}
	return &intent, nil
}

// RefundParams 是退款参数。
type RefundParams struct {
	PaymentIntent  string
	Charge         string
	Amount         int64  // 0 表示全额
	Reason         string // duplicate/fraudulent/requested_by_customer
	Metadata       map[string]string
	IdempotencyKey string
}

// Refund 是退款响应常用字段。
type Refund struct {
	ID            string            `json:"id"`
	Amount        int64             `json:"amount"`
	Currency      string            `json:"currency"`
	Status        string            `json:"status"`
	PaymentIntent string            `json:"payment_intent"`
	Charge        string            `json:"charge"`
	Reason        string            `json:"reason"`
	Created       int64             `json:"created"`
	Metadata      map[string]string `json:"metadata"`
	Raw           json.RawMessage   `json:"-"`
}

// CreateRefund 创建退款。
func (c *Client) CreateRefund(ctx context.Context, params RefundParams) (*Refund, error) {
	if params.PaymentIntent == "" && params.Charge == "" {
		return nil, errors.New("stripe: payment_intent or charge required")
	}
	form := url.Values{}
	if params.PaymentIntent != "" {
		form.Set("payment_intent", params.PaymentIntent)
	}
	if params.Charge != "" {
		form.Set("charge", params.Charge)
	}
	if params.Amount > 0 {
		form.Set("amount", strconv.FormatInt(params.Amount, 10))
	}
	if params.Reason != "" {
		form.Set("reason", params.Reason)
	}
	addMetadata(form, "metadata", params.Metadata)
	var refund Refund
	if err := c.do(ctx, http.MethodPost, "/refunds", form, params.IdempotencyKey, &refund); err != nil {
		return nil, err
	}
	return &refund, nil
}

// RetrieveRefund 查询退款。
func (c *Client) RetrieveRefund(ctx context.Context, id string) (*Refund, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("stripe: refund id required")
	}
	var refund Refund
	if err := c.do(ctx, http.MethodGet, "/refunds/"+url.PathEscape(id), nil, "", &refund); err != nil {
		return nil, err
	}
	return &refund, nil
}

func (c *Client) do(ctx context.Context, method, path string, form url.Values, idempotencyKey string, out any) error {
	var body []byte
	if form != nil {
		body = []byte(form.Encode())
	}
	var lastErr error
	for attempt := 0; attempt <= c.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := *c.endpoint
		target.Path = strings.TrimRight(c.endpoint.Path, "/") + path
		var reader io.Reader
		if body != nil {
			reader = strings.NewReader(string(body))
		}
		req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
		if err != nil {
			return fmt.Errorf("stripe: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.secretKey)
		if body != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if c.apiVersion != "" {
			req.Header.Set("Stripe-Version", c.apiVersion)
		}
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		resp, err := c.client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("stripe: request: %w", err)
			if attempt < c.retries {
				if !sleep(ctx, c.backoff, attempt) {
					return ctx.Err()
				}
				continue
			}
			return lastErr
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("stripe: read response: %w", readErr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			var payload struct {
				Error struct {
					Type    string `json:"type"`
					Code    string `json:"code"`
					Param   string `json:"param"`
					Message string `json:"message"`
				} `json:"error"`
			}
			_ = json.Unmarshal(data, &payload)
			apiErr := &APIError{Status: resp.StatusCode, Type: payload.Error.Type,
				Code: payload.Error.Code, Param: payload.Error.Param, Message: payload.Error.Message}
			lastErr = apiErr
			if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < c.retries {
				if !sleep(ctx, c.backoff, attempt) {
					return ctx.Err()
				}
				continue
			}
			return apiErr
		}
		if out != nil && len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("stripe: decode response: %w", err)
			}
			switch value := out.(type) {
			case *PaymentIntent:
				value.Raw = append(json.RawMessage(nil), data...)
			case *Refund:
				value.Raw = append(json.RawMessage(nil), data...)
			}
		}
		return nil
	}
	return lastErr
}

func addMetadata(form url.Values, prefix string, metadata map[string]string) {
	for key, value := range metadata {
		if key == "" {
			continue
		}
		form.Set(prefix+"["+key+"]", value)
	}
}

func sleep(ctx context.Context, base time.Duration, attempt int) bool {
	delay := base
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
