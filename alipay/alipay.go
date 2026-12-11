// Package alipay 实现支付宝开放平台 RSA2 请求签名、同步响应验签、
// 当面付/APP/电脑网站支付与异步通知验签。
package alipay

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidConfig = fmt.Errorf("alipay: invalid config")
	ErrSignature     = fmt.Errorf("alipay: invalid signature")
	ErrAppID         = fmt.Errorf("alipay: app id mismatch")
)

// APIError 是支付宝同步响应中的业务错误。
type APIError struct {
	Code    string
	Msg     string
	SubCode string
	SubMsg  string
}

func (e *APIError) Error() string {
	if e == nil {
		return "alipay: api error"
	}
	if e.SubCode != "" {
		return fmt.Sprintf("alipay: %s/%s: %s", e.Code, e.SubCode, e.SubMsg)
	}
	return fmt.Sprintf("alipay: %s: %s", e.Code, e.Msg)
}

// Config 配置支付宝客户端。
type Config struct {
	AppID          string
	PrivateKeyPEM  string
	PrivateKeyFile string
	PublicKeyPEM   string // 支付宝公钥
	PublicKeyFile  string
	NotifyURL      string

	Endpoint string         // 默认 https://openapi.alipay.com/gateway.do
	Charset  string         // 默认 utf-8
	SignType string         // 默认 RSA2
	Location *time.Location // 时间戳时区，默认 GMT+8

	HTTPClient *http.Client
	Timeout    time.Duration

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

// Client 是并发安全的支付宝开放平台客户端。
type Client struct {
	appID      string
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
	notifyURL  string
	endpoint   string
	charset    string
	signType   string
	location   *time.Location
	client     *http.Client
	now        func() time.Time
}

const defaultEndpoint = "https://openapi.alipay.com/gateway.do"

// NotifySuccess 是异步通知处理成功后应返回的响应体。
const NotifySuccess = "success"

// New 创建支付宝客户端。
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AppID) == "" {
		return nil, fmt.Errorf("%w: app id required", ErrInvalidConfig)
	}
	if (strings.TrimSpace(cfg.PrivateKeyPEM) == "") == (strings.TrimSpace(cfg.PrivateKeyFile) == "") {
		return nil, fmt.Errorf("%w: provide private key pem or file, not both", ErrInvalidConfig)
	}
	if (strings.TrimSpace(cfg.PublicKeyPEM) == "") == (strings.TrimSpace(cfg.PublicKeyFile) == "") {
		return nil, fmt.Errorf("%w: provide alipay public key pem or file, not both", ErrInvalidConfig)
	}
	privatePEM := cfg.PrivateKeyPEM
	if privatePEM == "" {
		data, err := os.ReadFile(cfg.PrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read private key: %v", ErrInvalidConfig, err)
		}
		privatePEM = string(data)
	}
	publicPEM := cfg.PublicKeyPEM
	if publicPEM == "" {
		data, err := os.ReadFile(cfg.PublicKeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read alipay public key: %v", ErrInvalidConfig, err)
		}
		publicPEM = string(data)
	}
	privateKey, err := parseRSAPrivateKey(privatePEM)
	if err != nil {
		return nil, err
	}
	publicKey, err := parseRSAPublicKey(publicPEM)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid endpoint %q", ErrInvalidConfig, endpoint)
	}
	if cfg.Charset == "" {
		cfg.Charset = "utf-8"
	}
	if cfg.SignType == "" {
		cfg.SignType = "RSA2"
	}
	if !strings.EqualFold(cfg.SignType, "RSA2") {
		return nil, fmt.Errorf("%w: only RSA2 supported", ErrInvalidConfig)
	}
	if cfg.Location == nil {
		cfg.Location = time.FixedZone("CST", 8*3600)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &Client{
		appID:      cfg.AppID,
		privateKey: privateKey,
		publicKey:  publicKey,
		notifyURL:  cfg.NotifyURL,
		endpoint:   endpoint,
		charset:    cfg.Charset,
		signType:   cfg.SignType,
		location:   cfg.Location,
		client:     client,
		now:        cfg.Now,
	}, nil
}

func parseRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("%w: private key is not PEM", ErrInvalidConfig)
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PrivateKey); ok {
			return rsaKey, nil
		}
		return nil, fmt.Errorf("%w: private key is not RSA", ErrInvalidConfig)
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, fmt.Errorf("%w: unsupported private key", ErrInvalidConfig)
}

func parseRSAPublicKey(raw string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("%w: public key is not PEM", ErrInvalidConfig)
	}
	if key, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PublicKey); ok {
			return rsaKey, nil
		}
		return nil, fmt.Errorf("%w: public key is not RSA", ErrInvalidConfig)
	}
	if key, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, fmt.Errorf("%w: unsupported public key", ErrInvalidConfig)
}

// commonParams 构造公共请求参数。
func (c *Client) commonParams(method, notifyURL string) map[string]string {
	params := map[string]string{
		"app_id":    c.appID,
		"method":    method,
		"format":    "JSON",
		"charset":   c.charset,
		"sign_type": c.signType,
		"timestamp": c.now().In(c.location).Format("2006-01-02 15:04:05"),
		"version":   "1.0",
	}
	if notifyURL != "" {
		params["notify_url"] = notifyURL
	}
	return params
}

func (c *Client) signParams(params map[string]string) (string, error) {
	keys := make([]string, 0, len(params))
	for key := range params {
		if key == "sign" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, key := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(params[key])
	}
	digest := sha256.Sum256([]byte(b.String()))
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("alipay: sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(signature), nil
}

func (c *Client) verifyParams(params map[string]string, signature string) error {
	keys := make([]string, 0, len(params))
	for key := range params {
		if key == "sign" || key == "sign_type" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, key := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(params[key])
	}
	decoded, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: invalid base64", ErrSignature)
	}
	digest := sha256.Sum256([]byte(b.String()))
	if err := rsa.VerifyPKCS1v15(c.publicKey, crypto.SHA256, digest[:], decoded); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}

func (c *Client) verifyResponse(content []byte, signature string) error {
	decoded, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: invalid base64", ErrSignature)
	}
	digest := sha256.Sum256(content)
	if err := rsa.VerifyPKCS1v15(c.publicKey, crypto.SHA256, digest[:], decoded); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}

// do 调用同步接口并验签响应。
func (c *Client) do(ctx context.Context, method string, biz any, extra map[string]string, out any) error {
	params := c.commonParams(method, extra["notify_url"])
	for key, value := range extra {
		if key == "notify_url" {
			continue
		}
		params[key] = value
	}
	if biz != nil {
		data, err := json.Marshal(biz)
		if err != nil {
			return fmt.Errorf("alipay: marshal biz content: %w", err)
		}
		params["biz_content"] = string(data)
	}
	signature, err := c.signParams(params)
	if err != nil {
		return err
	}
	params["sign"] = signature
	form := url.Values{}
	for key, value := range params {
		form.Set(key, value)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("alipay: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset="+c.charset)
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("alipay: request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("alipay: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &APIError{Code: strconv.Itoa(resp.StatusCode), Msg: strings.TrimSpace(string(body))}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("alipay: decode response: %w", err)
	}
	responseKey := strings.ReplaceAll(method, ".", "_") + "_response"
	node, ok := envelope[responseKey]
	if !ok {
		node, ok = envelope["error_response"]
	}
	if !ok {
		return fmt.Errorf("alipay: response node %s missing", responseKey)
	}
	var signatureValue string
	if raw, ok := envelope["sign"]; ok {
		_ = json.Unmarshal(raw, &signatureValue)
	}
	if signatureValue == "" {
		return fmt.Errorf("%w: response sign missing", ErrSignature)
	}
	if err := c.verifyResponse(node, signatureValue); err != nil {
		return err
	}
	var status struct {
		Code    string `json:"code"`
		Msg     string `json:"msg"`
		SubCode string `json:"sub_code"`
		SubMsg  string `json:"sub_msg"`
	}
	if err := json.Unmarshal(node, &status); err != nil {
		return fmt.Errorf("alipay: decode response status: %w", err)
	}
	if status.Code != "10000" {
		return &APIError{Code: status.Code, Msg: status.Msg, SubCode: status.SubCode, SubMsg: status.SubMsg}
	}
	if out != nil {
		if err := json.Unmarshal(node, out); err != nil {
			return fmt.Errorf("alipay: decode response: %w", err)
		}
	}
	return nil
}

func (c *Client) notifyURLOrDefault(notifyURL string) string {
	if strings.TrimSpace(notifyURL) != "" {
		return notifyURL
	}
	return c.notifyURL
}

// buildSignedParams 用于页面/APP 支付，返回已带 sign 的参数。
func (c *Client) buildSignedParams(params map[string]string) (url.Values, error) {
	signature, err := c.signParams(params)
	if err != nil {
		return nil, err
	}
	params["sign"] = signature
	values := url.Values{}
	for key, value := range params {
		values.Set(key, value)
	}
	return values, nil
}
