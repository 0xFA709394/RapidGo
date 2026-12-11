// Package wechatpay 实现微信支付 API v3 的服务端签名、下单、查询、关闭订单、
// 退款/退款查询与支付结果通知验签/解密。
package wechatpay

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidConfig = errors.New("wechatpay: invalid config")
	ErrSignature     = errors.New("wechatpay: invalid signature")
	ErrExpired       = errors.New("wechatpay: timestamp outside tolerance")
	ErrDecrypt       = errors.New("wechatpay: decrypt failed")
)

// APIError 是微信支付返回的业务错误。
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e == nil {
		return "wechatpay: api error"
	}
	return fmt.Sprintf("wechatpay: %s (%d): %s", e.Code, e.Status, e.Message)
}

// Config 配置微信支付 API v3 客户端。
type Config struct {
	MchID          string
	AppID          string
	SerialNo       string // 商户 API 证书序列号
	PrivateKeyPEM  string
	PrivateKeyFile string

	APIv3Key string // 32 字节 APIv3 密钥，用于通知解密

	PlatformCertPEM  string // 微信支付平台证书（通知/响应验签）
	PlatformCertFile string

	Endpoint   string // 默认 https://api.mch.weixin.qq.com
	HTTPClient *http.Client
	Timeout    time.Duration
	Tolerance  time.Duration // 通知/响应时间戳容忍窗口，默认 5m

	Now   func() time.Time
	Nonce func() string
}

// Client 是并发安全的微信支付 API v3 客户端。
type Client struct {
	mchID       string
	appID       string
	serialNo    string
	privateKey  *rsa.PrivateKey
	apiV3Key    []byte
	platformKey *rsa.PublicKey
	endpoint    *url.URL
	client      *http.Client
	tolerance   time.Duration
	now         func() time.Time
	nonce       func() string
}

// New 创建微信支付客户端。
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.MchID) == "" || strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.SerialNo) == "" {
		return nil, fmt.Errorf("%w: mch id, app id and serial no required", ErrInvalidConfig)
	}
	if (strings.TrimSpace(cfg.PrivateKeyPEM) == "") == (strings.TrimSpace(cfg.PrivateKeyFile) == "") {
		return nil, fmt.Errorf("%w: provide private key pem or file, not both", ErrInvalidConfig)
	}
	keyPEM := cfg.PrivateKeyPEM
	if keyPEM == "" {
		data, err := os.ReadFile(cfg.PrivateKeyFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read private key: %v", ErrInvalidConfig, err)
		}
		keyPEM = string(data)
	}
	key, err := parseRSAPrivateKey(keyPEM)
	if err != nil {
		return nil, err
	}
	if len(cfg.APIv3Key) != 32 {
		return nil, fmt.Errorf("%w: api v3 key must be 32 bytes", ErrInvalidConfig)
	}
	platformKey, err := loadPlatformKey(cfg.PlatformCertPEM, cfg.PlatformCertFile)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = "https://api.mch.weixin.qq.com"
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%w: endpoint must be https: %q", ErrInvalidConfig, endpoint)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.Tolerance <= 0 {
		cfg.Tolerance = 5 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Nonce == nil {
		cfg.Nonce = randomNonce
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &Client{
		mchID:       cfg.MchID,
		appID:       cfg.AppID,
		serialNo:    cfg.SerialNo,
		privateKey:  key,
		apiV3Key:    []byte(cfg.APIv3Key),
		platformKey: platformKey,
		endpoint:    u,
		client:      client,
		tolerance:   cfg.Tolerance,
		now:         cfg.Now,
		nonce:       cfg.Nonce,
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
	return nil, fmt.Errorf("%w: unsupported private key format", ErrInvalidConfig)
}

func loadPlatformKey(certPEM, certFile string) (*rsa.PublicKey, error) {
	if strings.TrimSpace(certPEM) == "" && strings.TrimSpace(certFile) == "" {
		return nil, nil
	}
	if strings.TrimSpace(certPEM) != "" && strings.TrimSpace(certFile) != "" {
		return nil, fmt.Errorf("%w: provide platform cert pem or file, not both", ErrInvalidConfig)
	}
	raw := certPEM
	if raw == "" {
		data, err := os.ReadFile(certFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read platform cert: %v", ErrInvalidConfig, err)
		}
		raw = string(data)
	}
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, fmt.Errorf("%w: platform cert is not PEM", ErrInvalidConfig)
	}
	if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
		if key, ok := cert.PublicKey.(*rsa.PublicKey); ok {
			return key, nil
		}
	}
	if key, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PublicKey); ok {
			return rsaKey, nil
		}
	}
	if key, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, fmt.Errorf("%w: unsupported platform public key", ErrInvalidConfig)
}

func randomNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf)
}

func (c *Client) requestURL(path string, query url.Values) *url.URL {
	u := *c.endpoint
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = query.Encode()
	return &u
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("wechatpay: marshal body: %w", err)
		}
	}
	u := c.requestURL(path, query)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("wechatpay: build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if err := c.signRequest(req, payload); err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("wechatpay: request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("wechatpay: read response: %w", err)
	}
	if c.platformKey != nil {
		if err := c.verifyMessage(resp.Header, respBody); err != nil {
			return err
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var payload struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(respBody, &payload)
		return &APIError{Status: resp.StatusCode, Code: payload.Code, Message: payload.Message}
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("wechatpay: decode response: %w", err)
		}
	}
	return nil
}

func (c *Client) signRequest(req *http.Request, payload []byte) error {
	nonce := c.nonce()
	timestamp := c.now().Unix()
	message := req.Method + "\n" + req.URL.RequestURI() + "\n" + strconv.FormatInt(timestamp, 10) + "\n" +
		nonce + "\n" + string(payload) + "\n"
	signature, err := signRSA(c.privateKey, message)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",timestamp="%d",serial_no="%s",signature="%s"`,
		c.mchID, nonce, timestamp, c.serialNo, signature,
	))
	return nil
}

func (c *Client) verifyMessage(header http.Header, body []byte) error {
	if c.platformKey == nil {
		return nil
	}
	timestamp := header.Get("Wechatpay-Timestamp")
	nonce := header.Get("Wechatpay-Nonce")
	signature := header.Get("Wechatpay-Signature")
	if timestamp == "" || nonce == "" || signature == "" {
		return fmt.Errorf("%w: missing wechatpay headers", ErrSignature)
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp", ErrSignature)
	}
	if diff := c.now().Sub(time.Unix(ts, 0)); diff > c.tolerance || diff < -c.tolerance {
		return ErrExpired
	}
	message := timestamp + "\n" + nonce + "\n" + string(body) + "\n"
	return verifyRSA(c.platformKey, message, signature)
}

func signRSA(key *rsa.PrivateKey, message string) (string, error) {
	digest := sha256.Sum256([]byte(message))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("wechatpay: sign: %w", err)
	}
	return base64.StdEncoding.EncodeToString(signature), nil
}

func verifyRSA(key *rsa.PublicKey, message, signature string) error {
	decoded, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: invalid base64", ErrSignature)
	}
	digest := sha256.Sum256([]byte(message))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], decoded); err != nil {
		return fmt.Errorf("%w: %v", ErrSignature, err)
	}
	return nil
}

func (c *Client) decryptResource(nonce, associatedData, ciphertext string) ([]byte, error) {
	key, err := aes.NewCipher(c.apiV3Key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	gcm, err := cipher.NewGCM(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	nonceBytes := []byte(nonce)
	if len(nonceBytes) != gcm.NonceSize() {
		return nil, fmt.Errorf("%w: invalid nonce", ErrDecrypt)
	}
	data, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ciphertext", ErrDecrypt)
	}
	plaintext, err := gcm.Open(nil, nonceBytes, data, []byte(associatedData))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}
