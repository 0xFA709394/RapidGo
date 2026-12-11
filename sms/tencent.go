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
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// TencentConfig 配置腾讯云短信（SMS 2021-01-11，TC3-HMAC-SHA256）。
type TencentConfig struct {
	SecretID   string
	SecretKey  string
	SdkAppID   string // 短信应用 SdkAppId
	SignName   string // 默认签名
	TemplateID string // 默认模板 ID
	Region     string // 默认 ap-guangzhou
	Endpoint   string // 默认 https://sms.tencentcloudapi.com

	ExtendCode   string
	HTTPClient   *http.Client
	Timeout      time.Duration
	MaxRetries   int
	RetryBackoff time.Duration
	Now          func() time.Time
}

// TencentSender 直连腾讯云短信 SendSms。
type TencentSender struct {
	secretID   string
	secretKey  string
	sdkAppID   string
	signName   string
	templateID string
	region     string
	endpoint   *url.URL
	extendCode string
	client     *http.Client
	retries    int
	backoff    time.Duration
	now        func() time.Time
}

var _ Sender = (*TencentSender)(nil)

// NewTencentSender 创建腾讯云短信发送器。
func NewTencentSender(cfg TencentConfig) (*TencentSender, error) {
	if strings.TrimSpace(cfg.SecretID) == "" || strings.TrimSpace(cfg.SecretKey) == "" || strings.TrimSpace(cfg.SdkAppID) == "" {
		return nil, fmt.Errorf("sms: tencent secret id/key and sdk app id required")
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://sms.tencentcloudapi.com"
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("sms: invalid tencent endpoint %q", endpoint)
	}
	if cfg.Region == "" {
		cfg.Region = "ap-guangzhou"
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
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &TencentSender{
		secretID: cfg.SecretID, secretKey: cfg.SecretKey, sdkAppID: cfg.SdkAppID,
		signName: cfg.SignName, templateID: cfg.TemplateID, region: cfg.Region,
		endpoint: u, extendCode: cfg.ExtendCode, client: cfg.HTTPClient,
		retries: cfg.MaxRetries, backoff: cfg.RetryBackoff, now: cfg.Now,
	}, nil
}

// Send 调用 SendSms。默认不重试，避免网络超时后重复发送。
func (s *TencentSender) Send(ctx context.Context, msg Message) (Result, error) {
	prepared, err := prepareMessage(msg, s.signName, s.templateID)
	if err != nil {
		return Result{}, err
	}
	if prepared.SignName == "" {
		return Result{}, fmt.Errorf("%w: tencent sign name required", ErrInvalidMessage)
	}
	if prepared.Template == "" {
		return Result{}, fmt.Errorf("%w: tencent template id required", ErrInvalidMessage)
	}
	params := tencentTemplateParams(prepared)
	if params == nil {
		params = []string{}
	}
	body := map[string]any{
		"PhoneNumberSet":   []string{prepared.To},
		"SmsSdkAppId":      s.sdkAppID,
		"SignName":         prepared.SignName,
		"TemplateId":       prepared.Template,
		"TemplateParamSet": params,
	}
	if prepared.RequestID != "" {
		body["SessionContext"] = prepared.RequestID
	}
	if s.extendCode != "" {
		body["ExtendCode"] = s.extendCode
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Result{}, fmt.Errorf("sms: marshal tencent request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= s.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		result, err := s.sendOnce(ctx, payload)
		if err == nil {
			return result, nil
		}
		lastErr = err
		var providerErr *ProviderError
		retryable := false
		if errors.As(err, &providerErr) {
			retryable = providerErr.Code == "RequestLimitExceeded" || providerErr.Code == "InternalError" || providerErr.Status == http.StatusTooManyRequests || providerErr.Status >= 500
		} else if errors.Is(err, context.DeadlineExceeded) {
			retryable = false
		} else {
			retryable = true
		}
		if !retryable || attempt >= s.retries {
			return Result{}, err
		}
		timer := time.NewTimer(s.backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Result{}, ctx.Err()
		case <-timer.C:
		}
	}
	return Result{}, lastErr
}

func (s *TencentSender) sendOnce(ctx context.Context, payload []byte) (Result, error) {
	timestamp := s.now().UTC().Unix()
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	host := s.endpoint.Host
	canonicalHeaders := "content-type:application/json; charset=utf-8\nhost:" + host + "\n"
	signedHeaders := "content-type;host"
	payloadHash := sha256Hex(payload)
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/sms/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+s.secretKey), date)
	secretService := hmacSHA256(secretDate, "sms")
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))
	authorization := "TC3-HMAC-SHA256 Credential=" + s.secretID + "/" + scope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return Result{}, fmt.Errorf("sms: build tencent request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", authorization)
	req.Header.Set("X-TC-Action", "SendSms")
	req.Header.Set("X-TC-Version", "2021-01-11")
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))
	if s.region != "" {
		req.Header.Set("X-TC-Region", s.region)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("sms: tencent request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, fmt.Errorf("sms: read tencent response: %w", err)
	}
	var response struct {
		Response struct {
			SendStatusSet []struct {
				SerialNo       string `json:"SerialNo"`
				PhoneNumber    string `json:"PhoneNumber"`
				Fee            int    `json:"Fee"`
				SessionContext string `json:"SessionContext"`
				Code           string `json:"Code"`
				Message        string `json:"Message"`
			} `json:"SendStatusSet"`
			RequestID string `json:"RequestId"`
			Error     *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return Result{}, &ProviderError{Provider: "tencent", Status: resp.StatusCode,
			Code: "InvalidResponse", Message: strings.TrimSpace(string(data))}
	}
	if response.Response.Error != nil {
		return Result{}, &ProviderError{Provider: "tencent", Status: resp.StatusCode,
			Code: response.Response.Error.Code, Message: response.Response.Error.Message}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, &ProviderError{Provider: "tencent", Status: resp.StatusCode,
			Code: "HTTPError", Message: strings.TrimSpace(string(data))}
	}
	if len(response.Response.SendStatusSet) == 0 {
		return Result{}, &ProviderError{Provider: "tencent", Code: "EmptyStatus", Message: "empty SendStatusSet"}
	}
	status := response.Response.SendStatusSet[0]
	if status.Code != "Ok" {
		return Result{}, &ProviderError{Provider: "tencent", Code: status.Code, Message: status.Message}
	}
	return Result{MessageID: status.SerialNo, RequestID: response.Response.RequestID, Provider: "tencent"}, nil
}

func tencentTemplateParams(msg Message) []string {
	if msg.TemplateParams != nil {
		return append([]string(nil), msg.TemplateParams...)
	}
	if len(msg.Params) == 0 {
		return nil
	}
	keys := make([]string, 0, len(msg.Params))
	for key := range msg.Params {
		keys = append(keys, key)
	}
	numeric := true
	for _, key := range keys {
		if _, err := strconv.Atoi(key); err != nil {
			numeric = false
			break
		}
	}
	if numeric {
		sort.Slice(keys, func(i, j int) bool {
			a, _ := strconv.Atoi(keys[i])
			b, _ := strconv.Atoi(keys[j])
			return a < b
		})
	} else {
		sort.Strings(keys)
	}
	params := make([]string, 0, len(keys))
	for _, key := range keys {
		params = append(params, msg.Params[key])
	}
	return params
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
