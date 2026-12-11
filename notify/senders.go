package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/rapidgo/rapidgo/metrics"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// SlackConfig 配置 Slack Incoming Webhook。
type SlackConfig struct {
	WebhookURL string
	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址。
	// 与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// SlackSender 发送 Slack 消息。
type SlackSender struct {
	url  string
	opts httpOptions
}

// NewSlack 创建 Slack 发送器。
func NewSlack(cfg SlackConfig) (*SlackSender, error) {
	if !validURL(cfg.WebhookURL) {
		return nil, fmt.Errorf("notify: invalid slack webhook url")
	}
	opts, err := newHTTPOptions(cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries, cfg.RetryBackoff, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, cfg.Metrics)
	if err != nil {
		return nil, err
	}
	return &SlackSender{url: cfg.WebhookURL, opts: opts}, nil
}

// Send 发送 Slack 消息。
func (s *SlackSender) Send(ctx context.Context, message Message) error {
	if err := message.validate(); err != nil {
		return err
	}
	content := message.content()
	if err := checkLength("slack", content, 40000); err != nil {
		return err
	}
	return postJSON(ctx, "slack", s.url, s.opts, nil, map[string]string{"text": content})
}

// TelegramConfig 配置 Telegram Bot。
type TelegramConfig struct {
	BotToken   string
	ChatID     string
	Endpoint   string // 默认 https://api.telegram.org
	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址。
	// 与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// TelegramSender 通过 Bot API 发送消息。
type TelegramSender struct {
	url    string
	chatID string
	opts   httpOptions
}

// NewTelegram 创建 Telegram 发送器。
func NewTelegram(cfg TelegramConfig) (*TelegramSender, error) {
	token := strings.TrimSpace(cfg.BotToken)
	chatID := strings.TrimSpace(cfg.ChatID)
	if token == "" || strings.Contains(token, "/") {
		return nil, errors.New("notify: telegram bot token required")
	}
	if chatID == "" {
		return nil, errors.New("notify: telegram chat id required")
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.telegram.org"
	}
	if !validURL(endpoint) {
		return nil, errors.New("notify: invalid telegram endpoint")
	}
	opts, err := newHTTPOptions(cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries, cfg.RetryBackoff, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, cfg.Metrics)
	if err != nil {
		return nil, err
	}
	return &TelegramSender{url: strings.TrimRight(endpoint, "/") + "/bot" + token + "/sendMessage", chatID: chatID, opts: opts}, nil
}

// Send 发送 Telegram 消息。
func (s *TelegramSender) Send(ctx context.Context, message Message) error {
	if err := message.validate(); err != nil {
		return err
	}
	content := message.content()
	if err := checkLength("telegram", content, 4096); err != nil {
		return err
	}
	payload := map[string]any{"chat_id": s.chatID, "text": content, "disable_web_page_preview": true}
	if strings.TrimSpace(message.Markdown) != "" {
		payload["parse_mode"] = "Markdown"
	}
	return postJSON(ctx, "telegram", s.url, s.opts, nil, payload)
}

// DiscordConfig 配置 Discord Webhook。
type DiscordConfig struct {
	WebhookURL string
	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址。
	// 与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// DiscordSender 发送 Discord 消息。
type DiscordSender struct {
	url  string
	opts httpOptions
}

// NewDiscord 创建 Discord 发送器。
func NewDiscord(cfg DiscordConfig) (*DiscordSender, error) {
	if !validURL(cfg.WebhookURL) {
		return nil, errors.New("notify: invalid discord webhook url")
	}
	opts, err := newHTTPOptions(cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries, cfg.RetryBackoff, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, cfg.Metrics)
	if err != nil {
		return nil, err
	}
	return &DiscordSender{url: cfg.WebhookURL, opts: opts}, nil
}

// Send 发送 Discord 消息。
func (s *DiscordSender) Send(ctx context.Context, message Message) error {
	if err := message.validate(); err != nil {
		return err
	}
	content := message.content()
	if err := checkLength("discord", content, 2000); err != nil {
		return err
	}
	return postJSON(ctx, "discord", s.url, s.opts, nil, map[string]string{"content": content})
}

// WeComConfig 配置企业微信群机器人。
type WeComConfig struct {
	WebhookURL string
	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址。
	// 与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// WeComSender 发送企业微信机器人消息。
type WeComSender struct {
	url  string
	opts httpOptions
}

// NewWeCom 创建企业微信发送器。
func NewWeCom(cfg WeComConfig) (*WeComSender, error) {
	if !validURL(cfg.WebhookURL) {
		return nil, errors.New("notify: invalid wecom webhook url")
	}
	opts, err := newHTTPOptions(cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries, cfg.RetryBackoff, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, cfg.Metrics)
	if err != nil {
		return nil, err
	}
	return &WeComSender{url: cfg.WebhookURL, opts: opts}, nil
}

// Send 发送企业微信消息。
func (s *WeComSender) Send(ctx context.Context, message Message) error {
	if err := message.validate(); err != nil {
		return err
	}
	content := message.content()
	if err := checkLength("wecom", content, 4096); err != nil {
		return err
	}
	var payload map[string]any
	if strings.TrimSpace(message.Markdown) != "" {
		payload = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": content}}
	} else {
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": content}}
	}
	return postJSON(ctx, "wecom", s.url, s.opts, nil, payload)
}

// DingTalkConfig 配置钉钉群机器人。
type DingTalkConfig struct {
	WebhookURL string
	Secret     string // 可选加签密钥
	HTTPClient *http.Client
	// BlockPrivateNetworks 禁止默认 HTTPClient 访问回环/私网/链路本地/CGNAT 地址。
	// 与自定义 HTTPClient 互斥。
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
	Now                  func() time.Time
}

// DingTalkSender 发送钉钉机器人消息。
type DingTalkSender struct {
	url    string
	secret string
	opts   httpOptions
	now    func() time.Time
}

// NewDingTalk 创建钉钉发送器。
func NewDingTalk(cfg DingTalkConfig) (*DingTalkSender, error) {
	if !validURL(cfg.WebhookURL) {
		return nil, errors.New("notify: invalid dingtalk webhook url")
	}
	opts, err := newHTTPOptions(cfg.HTTPClient, cfg.Timeout, cfg.MaxRetries, cfg.RetryBackoff, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, cfg.Metrics)
	if err != nil {
		return nil, err
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &DingTalkSender{url: cfg.WebhookURL, secret: cfg.Secret, opts: opts, now: now}, nil
}

// Send 发送钉钉消息；配置 Secret 时自动 timestamp+sign 加签。
func (s *DingTalkSender) Send(ctx context.Context, message Message) error {
	if err := message.validate(); err != nil {
		return err
	}
	content := message.content()
	if err := checkLength("dingtalk", content, 20000); err != nil {
		return err
	}
	target := s.url
	if s.secret != "" {
		parsed, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("notify: parse dingtalk webhook: %w", err)
		}
		timestamp := strconv.FormatInt(s.now().UnixMilli(), 10)
		signature := dingTalkSign(s.secret, timestamp)
		query := parsed.Query()
		query.Set("timestamp", timestamp)
		query.Set("sign", signature)
		parsed.RawQuery = query.Encode()
		target = parsed.String()
	}
	var payload map[string]any
	if strings.TrimSpace(message.Markdown) != "" {
		title := strings.TrimSpace(message.Title)
		if title == "" {
			title = "通知"
		}
		payload = map[string]any{"msgtype": "markdown", "markdown": map[string]string{"title": title, "text": content}}
	} else {
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": content}}
	}
	return postJSON(ctx, "dingtalk", target, s.opts, nil, payload)
}

func dingTalkSign(secret, timestamp string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp + "\n" + secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func checkLength(provider, content string, max int) error {
	if utf8.RuneCountInString(content) > max {
		return fmt.Errorf("notify: %s message exceeds %d characters", provider, max)
	}
	return nil
}
