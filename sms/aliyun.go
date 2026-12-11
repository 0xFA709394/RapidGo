package sms

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/internal/retryafter"
	"github.com/rapidgo/rapidgo/uuid"
)

// AliyunConfig 配置阿里云短信（dysmsapi 2017-05-25）。
type AliyunConfig struct {
	AccessKeyID     string
	AccessKeySecret string
	Endpoint        string        // 默认 https://dysmsapi.aliyuncs.com
	RegionID        string        // 默认 cn-hangzhou
	SignName        string        // 默认短信签名
	TemplateCode    string        // 默认模板 CODE
	Timeout         time.Duration // 默认 5s
	MaxRetries      int           // 默认 0：短信非幂等，重试可能重复发送
	RetryBackoff    time.Duration // 默认 200ms
	Client          *http.Client

	// Now/Nonce 用于确定性测试；生产环境留空。
	Now   func() time.Time
	Nonce func() string
}

// AliyunSender 直连阿里云短信 OpenAPI。
type AliyunSender struct {
	accessKeyID     string
	accessKeySecret string
	endpoint        string
	regionID        string
	signName        string
	templateCode    string
	client          *http.Client
	maxRetries      int
	retryBackoff    time.Duration
	now             func() time.Time
	nonce           func() string
}

// NewAliyunSender 创建阿里云短信发送器。
func NewAliyunSender(cfg AliyunConfig) (*AliyunSender, error) {
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.AccessKeySecret) == "" {
		return nil, fmt.Errorf("sms: aliyun access key id and secret required")
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://dysmsapi.aliyuncs.com"
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("sms: invalid aliyun endpoint %q", endpoint)
	}
	if cfg.RegionID == "" {
		cfg.RegionID = "cn-hangzhou"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("sms: max retries must not be negative")
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: cfg.Timeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Nonce == nil {
		cfg.Nonce = uuid.NewString
	}
	return &AliyunSender{
		accessKeyID:     cfg.AccessKeyID,
		accessKeySecret: cfg.AccessKeySecret,
		endpoint:        strings.TrimRight(endpoint, "/"),
		regionID:        cfg.RegionID,
		signName:        cfg.SignName,
		templateCode:    cfg.TemplateCode,
		client:          cfg.Client,
		maxRetries:      cfg.MaxRetries,
		retryBackoff:    cfg.RetryBackoff,
		now:             cfg.Now,
		nonce:           cfg.Nonce,
	}, nil
}

// Send 调用 SendSms 接口。默认不重试，避免网络超时后重复发送。
func (s *AliyunSender) Send(ctx context.Context, msg Message) (Result, error) {
	prepared, err := prepareMessage(msg, s.signName, s.templateCode)
	if err != nil {
		return Result{}, err
	}
	if prepared.SignName == "" {
		return Result{}, fmt.Errorf("%w: aliyun sign name required", ErrInvalidMessage)
	}
	if prepared.Template == "" {
		return Result{}, fmt.Errorf("%w: aliyun template code required", ErrInvalidMessage)
	}
	templateParam := "{}"
	if len(prepared.Params) > 0 {
		data, err := json.Marshal(prepared.Params)
		if err != nil {
			return Result{}, fmt.Errorf("sms: marshal aliyun template params: %w", err)
		}
		templateParam = string(data)
	}
	params := map[string]string{
		"AccessKeyId":      s.accessKeyID,
		"Action":           "SendSms",
		"Format":           "JSON",
		"PhoneNumbers":     aliyunPhone(prepared.To),
		"RegionId":         s.regionID,
		"SignName":         prepared.SignName,
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   s.nonce(),
		"SignatureVersion": "1.0",
		"TemplateCode":     prepared.Template,
		"TemplateParam":    templateParam,
		"Timestamp":        s.now().UTC().Format("2006-01-02T15:04:05Z"),
		"Version":          "2017-05-25",
	}
	canonical := aliyunCanonical(params)
	stringToSign := "GET&%2F&" + aliyunPercentEncode(canonical)
	signature := aliyunSign(s.accessKeySecret, stringToSign)
	requestURL := s.endpoint + "/?" + canonical + "&Signature=" + aliyunPercentEncode(signature)

	var lastErr error
	for attempt := 0; attempt <= s.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
		if err != nil {
			return Result{}, fmt.Errorf("sms: build aliyun request: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = err
			if attempt < s.maxRetries && !sleepRetry(ctx, s.retryBackoff, attempt, 0) {
				return Result{}, ctx.Err()
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("sms: read aliyun response: %w", readErr)
			if attempt < s.maxRetries && !sleepRetry(ctx, s.retryBackoff, attempt, 0) {
				return Result{}, ctx.Err()
			}
			continue
		}
		var payload struct {
			Code      string `json:"Code"`
			Message   string `json:"Message"`
			RequestID string `json:"RequestId"`
			BizID     string `json:"BizId"`
		}
		_ = json.Unmarshal(body, &payload)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = &ProviderError{
				Provider: "aliyun",
				Code:     firstNonEmpty(payload.Code, strconv.Itoa(resp.StatusCode)),
				Message:  firstNonEmpty(payload.Message, strings.TrimSpace(string(body))),
				Status:   resp.StatusCode,
			}
			if retryableStatus(resp.StatusCode) && attempt < s.maxRetries &&
				sleepRetry(ctx, s.retryBackoff, attempt, retryafter.Parse(resp.Header.Get("Retry-After"), time.Now())) {
				continue
			}
			return Result{}, lastErr
		}
		if payload.Code != "OK" {
			// 阿里云业务错误：不重试，避免重复计费或触发风控。
			return Result{}, &ProviderError{
				Provider: "aliyun",
				Code:     payload.Code,
				Message:  payload.Message,
				Status:   resp.StatusCode,
			}
		}
		return Result{MessageID: payload.BizID, RequestID: payload.RequestID, Provider: "aliyun"}, nil
	}
	return Result{}, lastErr
}

// aliyunPhone 国内号码去掉 +86（阿里云要求 11 位），国际号码保留 E.164。
func aliyunPhone(phone string) string {
	if strings.HasPrefix(phone, "+86") && len(phone) == 14 {
		return phone[3:]
	}
	return phone
}

// aliyunPercentEncode 按阿里云 RPC 签名规则编码：仅保留 A-Za-z0-9-_.~，
// 空格编码为 %20（不是 +）。
func aliyunPercentEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0F])
		}
	}
	return b.String()
}

func aliyunCanonical(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, aliyunPercentEncode(k)+"="+aliyunPercentEncode(params[k]))
	}
	return strings.Join(parts, "&")
}

func aliyunSign(secret, stringToSign string) string {
	mac := hmac.New(sha1.New, []byte(secret+"&"))
	mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
