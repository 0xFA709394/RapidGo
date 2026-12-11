package stripe

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidSignature = errors.New("stripe: invalid webhook signature")
	ErrExpiredSignature = errors.New("stripe: webhook timestamp outside tolerance")
)

// Event 是 Webhook 事件常用字段。
type Event struct {
	ID              string `json:"id"`
	Type            string `json:"type"`
	APIVersion      string `json:"api_version"`
	Created         int64  `json:"created"`
	Livemode        bool   `json:"livemode"`
	PendingWebhooks int    `json:"pending_webhooks"`
	Data            struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
	Raw json.RawMessage `json:"-"`
}

// VerifyWebhook 验证 Stripe-Signature 并解析事件。
// tolerance<=0 使用默认 5 分钟；签名头可包含多个 v1。
func (c *Client) VerifyWebhook(payload []byte, signatureHeader string, tolerance time.Duration) (*Event, error) {
	if c == nil || c.webhookSecret == "" {
		return nil, errors.New("stripe: webhook secret required")
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	timestamp, signatures, err := parseSignatureHeader(signatureHeader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	signedAt := time.Unix(timestamp, 0)
	if now.Sub(signedAt) > tolerance || signedAt.Sub(now) > tolerance {
		return nil, ErrExpiredSignature
	}
	mac := hmac.New(sha256.New, []byte(c.webhookSecret))
	_, _ = mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	valid := false
	for _, signature := range signatures {
		if hmac.Equal([]byte(expected), []byte(strings.ToLower(signature))) {
			valid = true
			break
		}
	}
	if !valid {
		return nil, ErrInvalidSignature
	}
	var event Event
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	event.Raw = append(json.RawMessage(nil), payload...)
	return &event, nil
}

func parseSignatureHeader(header string) (int64, []string, error) {
	var timestamp int64
	var signatures []string
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "t":
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return 0, nil, ErrInvalidSignature
			}
			timestamp = parsed
		case "v1":
			if value = strings.TrimSpace(value); value != "" {
				signatures = append(signatures, value)
			}
		}
	}
	if timestamp == 0 || len(signatures) == 0 {
		return 0, nil, ErrInvalidSignature
	}
	return timestamp, signatures, nil
}
