// Package wechat 提供微信小程序服务端能力：code2Session 登录、用户数据解密、
// access_token 缓存、订阅消息发送与手机号获取。
package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidConfig = errors.New("wechat: invalid config")
	ErrDecrypt       = errors.New("wechat: decrypt failed")
)

// APIError 是微信接口返回的业务错误。
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	if e == nil {
		return "wechat: api error"
	}
	return fmt.Sprintf("wechat: api error %d: %s", e.Code, e.Message)
}

// Config 配置小程序客户端。
type Config struct {
	AppID      string
	AppSecret  string
	Endpoint   string // 默认 https://api.weixin.qq.com
	HTTPClient *http.Client
	Timeout    time.Duration
	Now        func() time.Time
}

// Client 是并发安全的小程序 API 客户端。
type Client struct {
	appID     string
	appSecret string
	base      *url.URL
	client    *http.Client
	now       func() time.Time

	tokenMu      sync.Mutex
	token        string
	tokenExpires time.Time
}

// New 创建小程序客户端。
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.AppSecret) == "" {
		return nil, fmt.Errorf("%w: app id and app secret required", ErrInvalidConfig)
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.weixin.qq.com"
	}
	base, err := url.Parse(endpoint)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("%w: invalid endpoint %q", ErrInvalidConfig, endpoint)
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
		appID: cfg.AppID, appSecret: cfg.AppSecret, base: base,
		client: client, now: cfg.Now,
	}, nil
}

// Session 是 code2Session 返回的登录态。SessionKey 只应在服务端使用，禁止下发客户端。
type Session struct {
	OpenID     string `json:"openid"`
	UnionID    string `json:"unionid,omitempty"`
	SessionKey string `json:"session_key"`
}

// Code2Session 用 wx.login 的 code 换取 openid/session_key。
func (c *Client) Code2Session(ctx context.Context, code string) (*Session, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("wechat: code required")
	}
	query := url.Values{
		"appid":      []string{c.appID},
		"secret":     []string{c.appSecret},
		"js_code":    []string{code},
		"grant_type": []string{"authorization_code"},
	}
	var response struct {
		OpenID     string `json:"openid"`
		UnionID    string `json:"unionid"`
		SessionKey string `json:"session_key"`
		ErrCode    int    `json:"errcode"`
		ErrMsg     string `json:"errmsg"`
	}
	if err := c.getJSON(ctx, "/sns/jscode2session", query, &response); err != nil {
		return nil, err
	}
	if response.ErrCode != 0 {
		return nil, &APIError{Code: response.ErrCode, Message: response.ErrMsg}
	}
	if response.OpenID == "" || response.SessionKey == "" {
		return nil, errors.New("wechat: incomplete code2session response")
	}
	return &Session{OpenID: response.OpenID, UnionID: response.UnionID, SessionKey: response.SessionKey}, nil
}

// DecryptUserData 解密 wx.getUserProfile 的 encryptedData/iv，并校验 watermark.appid。
func (c *Client) DecryptUserData(sessionKey, encryptedData, iv string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(sessionKey)
	if err != nil || len(key) != 16 {
		return nil, fmt.Errorf("%w: invalid session key", ErrDecrypt)
	}
	data, err := decodeBase64(encryptedData)
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%w: invalid encrypted data", ErrDecrypt)
	}
	ivBytes, err := decodeBase64(iv)
	if err != nil || len(ivBytes) != aes.BlockSize {
		return nil, fmt.Errorf("%w: invalid iv", ErrDecrypt)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: cipher", ErrDecrypt)
	}
	plaintext := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, ivBytes).CryptBlocks(plaintext, data)
	plaintext, err = pkcs7Unpad(plaintext, aes.BlockSize)
	if err != nil {
		return nil, fmt.Errorf("%w: padding", ErrDecrypt)
	}
	var payload struct {
		Watermark struct {
			AppID     string `json:"appid"`
			Timestamp int64  `json:"timestamp"`
		} `json:"watermark"`
	}
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return nil, fmt.Errorf("%w: json", ErrDecrypt)
	}
	if payload.Watermark.AppID != c.appID {
		return nil, fmt.Errorf("%w: watermark appid mismatch", ErrDecrypt)
	}
	return plaintext, nil
}

// AccessToken 返回缓存的 access_token，过期前自动刷新。
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token != "" && c.now().Before(c.tokenExpires) {
		return c.token, nil
	}
	query := url.Values{
		"grant_type": []string{"client_credential"},
		"appid":      []string{c.appID},
		"secret":     []string{c.appSecret},
	}
	var response struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err := c.getJSON(ctx, "/cgi-bin/token", query, &response); err != nil {
		return "", err
	}
	if response.ErrCode != 0 {
		return "", &APIError{Code: response.ErrCode, Message: response.ErrMsg}
	}
	if response.AccessToken == "" {
		return "", errors.New("wechat: empty access token")
	}
	ttl := time.Duration(response.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	if ttl > 5*time.Minute {
		ttl -= 5 * time.Minute
	}
	c.token = response.AccessToken
	c.tokenExpires = c.now().Add(ttl)
	return c.token, nil
}

// SubscribeMessage 是订阅消息参数。
type SubscribeMessage struct {
	ToUser           string                    `json:"touser"`
	TemplateID       string                    `json:"template_id"`
	Page             string                    `json:"page,omitempty"`
	Data             map[string]SubscribeValue `json:"data"`
	MiniprogramState string                    `json:"miniprogram_state,omitempty"`
	Lang             string                    `json:"lang,omitempty"`
}

// SubscribeValue 是订阅消息字段值。
type SubscribeValue struct {
	Value string `json:"value"`
}

// SendSubscribeMessage 发送小程序订阅消息；access_token 失效时自动刷新重试一次。
func (c *Client) SendSubscribeMessage(ctx context.Context, message SubscribeMessage) error {
	if strings.TrimSpace(message.ToUser) == "" || strings.TrimSpace(message.TemplateID) == "" {
		return errors.New("wechat: touser and template_id required")
	}
	if len(message.Data) == 0 {
		return errors.New("wechat: subscribe message data required")
	}
	return c.withToken(ctx, func(token string) error {
		query := url.Values{"access_token": []string{token}}
		var response apiResult
		if err := c.postJSON(ctx, "/cgi-bin/message/subscribe/send", query, message, &response); err != nil {
			return err
		}
		if response.ErrCode != 0 {
			return &APIError{Code: response.ErrCode, Message: response.ErrMsg}
		}
		return nil
	})
}

// PhoneInfo 是手机号信息。
type PhoneInfo struct {
	PhoneNumber     string `json:"phoneNumber"`
	PurePhoneNumber string `json:"purePhoneNumber"`
	CountryCode     string `json:"countryCode"`
	Watermark       struct {
		AppID     string `json:"appid"`
		Timestamp int64  `json:"timestamp"`
	} `json:"watermark"`
}

// GetPhoneNumber 用 getPhoneNumber 的 code 换取手机号。
func (c *Client) GetPhoneNumber(ctx context.Context, code string) (*PhoneInfo, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("wechat: phone code required")
	}
	var phone *PhoneInfo
	err := c.withToken(ctx, func(token string) error {
		query := url.Values{"access_token": []string{token}}
		var response struct {
			PhoneInfo
			ErrCode int    `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
		}
		if err := c.postJSON(ctx, "/wxa/business/getuserphonenumber", query, map[string]string{"code": code}, &response); err != nil {
			return err
		}
		if response.ErrCode != 0 {
			return &APIError{Code: response.ErrCode, Message: response.ErrMsg}
		}
		info := response.PhoneInfo
		if info.Watermark.AppID != "" && info.Watermark.AppID != c.appID {
			return fmt.Errorf("%w: phone watermark appid mismatch", ErrDecrypt)
		}
		if info.PhoneNumber == "" {
			return errors.New("wechat: empty phone number")
		}
		phone = &info
		return nil
	})
	if err != nil {
		return nil, err
	}
	return phone, nil
}

type apiResult struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (c *Client) withToken(ctx context.Context, fn func(token string) error) error {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return err
	}
	err = fn(token)
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Code == 40001 || apiErr.Code == 42001) {
		c.invalidate(token)
		token, tokenErr := c.AccessToken(ctx)
		if tokenErr != nil {
			return tokenErr
		}
		return fn(token)
	}
	return err
}

func (c *Client) invalidate(token string) {
	c.tokenMu.Lock()
	if c.token == token {
		c.token = ""
		c.tokenExpires = time.Time{}
	}
	c.tokenMu.Unlock()
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	return c.request(ctx, http.MethodGet, path, query, nil, out)
}

func (c *Client) postJSON(ctx context.Context, path string, query url.Values, body, out any) error {
	return c.request(ctx, http.MethodPost, path, query, body, out)
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, body, out any) error {
	target := *c.base
	target.Path = strings.TrimRight(c.base.Path, "/") + path
	if query != nil {
		target.RawQuery = query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("wechat: marshal request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return fmt.Errorf("wechat: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("wechat: request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("wechat: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wechat: http status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("wechat: decode response: %w", err)
		}
	}
	return nil
}

func decodeBase64(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if decoded, err := encoding.DecodeString(value); err == nil {
			return decoded, nil
		}
	}
	return nil, errors.New("invalid base64")
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("invalid data length")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > blockSize || padding > len(data) {
		return nil, errors.New("invalid padding")
	}
	for _, value := range data[len(data)-padding:] {
		if int(value) != padding {
			return nil, errors.New("invalid padding")
		}
	}
	return data[:len(data)-padding], nil
}
