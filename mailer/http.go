package mailer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/mail"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	httpclient "github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/metrics"
)

// HTTPError 是 HTTP 邮件服务商返回的错误。
type HTTPError struct {
	Provider string
	Status   int
	Body     string
}

func (e *HTTPError) Error() string {
	if e == nil {
		return "mailer: http provider error"
	}
	return fmt.Sprintf("mailer: %s status %d: %s", e.Provider, e.Status, e.Body)
}

// SendGridConfig 配置 SendGrid v3 发送器。
type SendGridConfig struct {
	APIKey   string
	From     string // 默认发件人
	Endpoint string // 默认 https://api.sendgrid.com/v3/mail/send

	HTTPClient           *http.Client
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// SendGridSender 通过 SendGrid v3 HTTP API 发送邮件。
type SendGridSender struct {
	apiKey   string
	from     string
	endpoint string
	client   *http.Client
	retries  int
	backoff  time.Duration
	metrics  *metrics.Metrics
}

var _ Sender = (*SendGridSender)(nil)

// NewSendGrid 创建 SendGrid 发送器。
func NewSendGrid(cfg SendGridConfig) (*SendGridSender, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("mailer: sendgrid api key required")
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.sendgrid.com/v3/mail/send"
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("mailer: invalid sendgrid endpoint %q", endpoint)
	}
	if cfg.MaxRetries < 0 {
		return nil, errors.New("mailer: max retries must not be negative")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	client, err := newHTTPMailerClient(cfg.HTTPClient, cfg.Timeout, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, u.Hostname())
	if err != nil {
		return nil, fmt.Errorf("mailer: %w", err)
	}
	return &SendGridSender{
		apiKey: cfg.APIKey, from: cfg.From, endpoint: endpoint,
		client: client, retries: cfg.MaxRetries, backoff: cfg.RetryBackoff, metrics: cfg.Metrics,
	}, nil
}

func mailErrorReason(err error) string {
	reason := "transport"
	var httpErr *HTTPError
	switch {
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.As(err, &httpErr):
		switch {
		case httpErr.Status == http.StatusTooManyRequests:
			reason = "rate_limited"
		case httpErr.Status >= 500:
			reason = "http_5xx"
		case httpErr.Status >= 400:
			reason = "http_4xx"
		}
	}
	return reason
}

func newHTTPMailerClient(client *http.Client, timeout time.Duration, blockPrivate bool, allowedHosts []string, onBlocked func(string, string), host string) (*http.Client, error) {
	if err := (httpclient.OutboundPolicy{BlockPrivateNetworks: blockPrivate, AllowedHosts: allowedHosts}).Validate(); err != nil {
		return nil, err
	}
	if len(allowedHosts) > 0 && !(httpclient.OutboundPolicy{AllowedHosts: allowedHosts}).AllowsHost(host) {
		return nil, fmt.Errorf("endpoint host %q is not allowlisted", host)
	}
	networkPolicy := blockPrivate || len(allowedHosts) > 0
	if networkPolicy && client != nil {
		return nil, errors.New("network policy cannot be combined with a custom HTTPClient")
	}
	if client != nil {
		return client, nil
	}
	transport := http.DefaultTransport
	if networkPolicy {
		transport = httpclient.SafeTransportWithPolicy(timeout, httpclient.OutboundPolicy{
			BlockPrivateNetworks: blockPrivate, AllowedHosts: allowedHosts, OnBlocked: onBlocked,
		})
	}
	return &http.Client{Timeout: timeout, Transport: transport}, nil
}

// Send 发送邮件。
func (s *SendGridSender) Send(ctx context.Context, message Message) (err error) {
	started := time.Now()
	defer func() {
		s.metrics.RecordMail("sendgrid", time.Since(started), err)
		if err != nil {
			s.metrics.RecordMailError("sendgrid", mailErrorReason(err))
		}
	}()
	preparedFrom, err := validateHTTPMessage(message, s.from)
	if err != nil {
		return err
	}
	from := preparedFrom
	payload := map[string]any{
		"personalizations": []map[string]any{{
			"to": emailList(message.To),
		}},
		"from":    sendGridAddress(from),
		"subject": message.Subject,
	}
	personalization := payload["personalizations"].([]map[string]any)[0]
	if len(message.Cc) > 0 {
		personalization["cc"] = emailList(message.Cc)
	}
	if len(message.Bcc) > 0 {
		personalization["bcc"] = emailList(message.Bcc)
	}
	var content []map[string]string
	if message.Text != "" {
		content = append(content, map[string]string{"type": "text/plain", "value": message.Text})
	}
	if message.HTML != "" {
		content = append(content, map[string]string{"type": "text/html", "value": message.HTML})
	}
	payload["content"] = content
	if message.ReplyTo != "" {
		addr, err := parseAddress(message.ReplyTo)
		if err != nil {
			return fmt.Errorf("mailer: invalid reply-to: %w", err)
		}
		payload["reply_to"] = sendGridAddress(addr)
	}
	if len(message.Headers) > 0 {
		headers, err := normalizeHeaders(message.Headers)
		if err != nil {
			return err
		}
		sgHeaders := map[string]string{}
		for _, header := range headers {
			sgHeaders[header.name] = header.value
		}
		payload["headers"] = sgHeaders
	}
	if len(message.Attachments) > 0 {
		attachments := make([]map[string]string, 0, len(message.Attachments))
		for _, attachment := range message.Attachments {
			if err := validateAttachment(attachment); err != nil {
				return err
			}
			contentType := attachment.ContentType
			if contentType == "" {
				contentType = "application/octet-stream"
			}
			attachments = append(attachments, map[string]string{
				"content":     base64.StdEncoding.EncodeToString(attachment.Data),
				"filename":    attachment.Filename,
				"type":        contentType,
				"disposition": "attachment",
			})
		}
		payload["attachments"] = attachments
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("mailer: marshal sendgrid payload: %w", err)
	}
	headers := map[string]string{
		"Authorization": "Bearer " + s.apiKey,
		"Content-Type":  "application/json",
	}
	return s.do(ctx, body, headers)
}

func (s *SendGridSender) do(ctx context.Context, body []byte, headers map[string]string) error {
	var lastErr error
	for attempt := 0; attempt <= s.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("mailer: sendgrid request: %w", err)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = &HTTPError{Provider: "sendgrid", Body: err.Error()}
			if attempt < s.retries && waitRetry(ctx, s.backoff, attempt) {
				continue
			}
			return lastErr
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return &HTTPError{Provider: "sendgrid", Status: resp.StatusCode, Body: readErr.Error()}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		lastErr = &HTTPError{Provider: "sendgrid", Status: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < s.retries {
			if waitRetry(ctx, s.backoff, attempt) {
				continue
			}
		}
		return lastErr
	}
	return lastErr
}

type sendGridEmail struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

func sendGridAddress(addr *mail.Address) sendGridEmail {
	return sendGridEmail{Email: addr.Address, Name: addr.Name}
}

func emailList(raw []string) []sendGridEmail {
	out := make([]sendGridEmail, 0, len(raw))
	for _, value := range raw {
		addr, err := parseAddress(value)
		if err != nil {
			continue
		}
		out = append(out, sendGridAddress(addr))
	}
	return out
}

// MailgunConfig 配置 Mailgun 发送器。
type MailgunConfig struct {
	Domain   string
	APIKey   string
	From     string // 默认发件人
	Endpoint string // 默认 https://api.mailgun.net

	HTTPClient           *http.Client
	BlockPrivateNetworks bool
	AllowedHosts         []string
	OnBlocked            func(host, reason string)
	Metrics              *metrics.Metrics
	Timeout              time.Duration
	MaxRetries           int
	RetryBackoff         time.Duration
}

// MailgunSender 通过 Mailgun HTTP API 发送邮件。
type MailgunSender struct {
	domain   string
	apiKey   string
	from     string
	endpoint string
	client   *http.Client
	retries  int
	backoff  time.Duration
	metrics  *metrics.Metrics
}

var _ Sender = (*MailgunSender)(nil)

// NewMailgun 创建 Mailgun 发送器。
func NewMailgun(cfg MailgunConfig) (*MailgunSender, error) {
	if strings.TrimSpace(cfg.Domain) == "" {
		return nil, errors.New("mailer: mailgun domain required")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("mailer: mailgun api key required")
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.mailgun.net"
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("mailer: invalid mailgun endpoint %q", endpoint)
	}
	if cfg.MaxRetries < 0 {
		return nil, errors.New("mailer: max retries must not be negative")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	client, err := newHTTPMailerClient(cfg.HTTPClient, cfg.Timeout, cfg.BlockPrivateNetworks, cfg.AllowedHosts, cfg.OnBlocked, u.Hostname())
	if err != nil {
		return nil, fmt.Errorf("mailer: %w", err)
	}
	return &MailgunSender{
		domain: cfg.Domain, apiKey: cfg.APIKey, from: cfg.From,
		endpoint: strings.TrimRight(endpoint, "/"),
		client:   client, retries: cfg.MaxRetries, backoff: cfg.RetryBackoff, metrics: cfg.Metrics,
	}, nil
}

// Send 发送邮件。
func (s *MailgunSender) Send(ctx context.Context, message Message) (err error) {
	started := time.Now()
	defer func() {
		s.metrics.RecordMail("mailgun", time.Since(started), err)
		if err != nil {
			s.metrics.RecordMailError("mailgun", mailErrorReason(err))
		}
	}()
	from, err := validateHTTPMessage(message, s.from)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := map[string][]string{
		"from":    {from.String()},
		"to":      message.To,
		"subject": {message.Subject},
	}
	if len(message.Cc) > 0 {
		fields["cc"] = message.Cc
	}
	if len(message.Bcc) > 0 {
		fields["bcc"] = message.Bcc
	}
	if message.Text != "" {
		fields["text"] = []string{message.Text}
	}
	if message.HTML != "" {
		fields["html"] = []string{message.HTML}
	}
	if message.ReplyTo != "" {
		replyTo, err := parseAddress(message.ReplyTo)
		if err != nil {
			return fmt.Errorf("mailer: invalid reply-to: %w", err)
		}
		fields["h:Reply-To"] = []string{replyTo.String()}
	}
	if len(message.Headers) > 0 {
		headers, err := normalizeHeaders(message.Headers)
		if err != nil {
			return err
		}
		for _, header := range headers {
			fields["h:"+header.name] = []string{header.value}
		}
	}
	for name, values := range fields {
		for _, value := range values {
			if err := writer.WriteField(name, value); err != nil {
				return fmt.Errorf("mailer: write mailgun field: %w", err)
			}
		}
	}
	for _, attachment := range message.Attachments {
		if err := validateAttachment(attachment); err != nil {
			return err
		}
		contentType := attachment.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		part, err := writer.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {`form-data; name="attachment"; filename="` + escapeQuotes(attachment.Filename) + `"`},
			"Content-Type":        {contentType},
		})
		if err != nil {
			return fmt.Errorf("mailer: create mailgun attachment: %w", err)
		}
		if _, err := part.Write(attachment.Data); err != nil {
			return fmt.Errorf("mailer: write mailgun attachment: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("mailer: close mailgun body: %w", err)
	}
	endpoint := s.endpoint + "/v3/" + url.PathEscape(s.domain) + "/messages"
	var lastErr error
	for attempt := 0; attempt <= s.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body.Bytes()))
		if err != nil {
			return fmt.Errorf("mailer: mailgun request: %w", err)
		}
		req.SetBasicAuth("api", s.apiKey)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = &HTTPError{Provider: "mailgun", Body: err.Error()}
			if attempt < s.retries && waitRetry(ctx, s.backoff, attempt) {
				continue
			}
			return lastErr
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return &HTTPError{Provider: "mailgun", Status: resp.StatusCode, Body: readErr.Error()}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		lastErr = &HTTPError{Provider: "mailgun", Status: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < s.retries {
			if waitRetry(ctx, s.backoff, attempt) {
				continue
			}
		}
		return lastErr
	}
	return lastErr
}

func validateHTTPMessage(message Message, defaultFrom string) (*mail.Address, error) {
	// 复用 SMTP 的完整校验（收件人、主题、正文、Header、附件）。
	if _, err := prepareMessage(message, defaultFrom); err != nil {
		return nil, err
	}
	from := message.From
	if from == "" {
		from = defaultFrom
	}
	return parseAddress(from)
}

func validateAttachment(attachment Attachment) error {
	if attachment.Filename == "" || strings.ContainsAny(attachment.Filename, "\r\n\x00/\\") {
		return errors.New("mailer: invalid attachment filename")
	}
	if attachment.ContentType != "" && strings.ContainsAny(attachment.ContentType, "\r\n") {
		return errors.New("mailer: invalid attachment content type")
	}
	return nil
}

func escapeQuotes(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`)
}

func waitRetry(ctx context.Context, base time.Duration, attempt int) bool {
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
