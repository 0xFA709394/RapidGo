package push

import (
	"bytes"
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
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	fcmScope       = "https://www.googleapis.com/auth/firebase.messaging"
	fcmMaxPayload  = 4096
	defaultFCMHost = "https://fcm.googleapis.com"
	defaultToken   = "https://oauth2.googleapis.com/token"
)

// FCMConfig 配置 Firebase Cloud Messaging HTTP v1 发送器。
type FCMConfig struct {
	CredentialsJSON []byte // 服务账号 JSON 内容
	CredentialsFile string // 服务账号 JSON 路径
	ProjectID       string // 可选覆盖 JSON 中的 project_id
	Endpoint        string // 默认 https://fcm.googleapis.com
	TokenURL        string // 可选覆盖服务账号 token_uri

	HTTPClient   *http.Client
	Timeout      time.Duration
	MaxRetries   int           // 5xx/429/网络错误重试，默认 0（避免重复推送）
	RetryBackoff time.Duration // 默认 200ms

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

type serviceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// FCMSender 使用 Google 服务账号 OAuth2 访问 FCM HTTP v1。
type FCMSender struct {
	projectID   string
	clientEmail string
	privateKey  *rsa.PrivateKey
	tokenURL    string
	sendURL     string
	client      *http.Client
	maxRetries  int
	backoff     time.Duration
	now         func() time.Time

	mu          sync.Mutex
	cachedToken string
	tokenExpiry time.Time
}

var _ Sender = (*FCMSender)(nil)

// NewFCM 创建 FCM 发送器。
func NewFCM(cfg FCMConfig) (*FCMSender, error) {
	if len(cfg.CredentialsJSON) == 0 && strings.TrimSpace(cfg.CredentialsFile) == "" {
		return nil, fmt.Errorf("%w: credentials required", ErrInvalidConfig)
	}
	if len(cfg.CredentialsJSON) > 0 && strings.TrimSpace(cfg.CredentialsFile) != "" {
		return nil, fmt.Errorf("%w: provide credentials json or file, not both", ErrInvalidConfig)
	}
	data := cfg.CredentialsJSON
	if len(data) == 0 {
		var err error
		data, err = os.ReadFile(cfg.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("%w: read credentials: %v", ErrInvalidConfig, err)
		}
	}
	var account serviceAccount
	if err := json.Unmarshal(data, &account); err != nil {
		return nil, fmt.Errorf("%w: parse credentials: %v", ErrInvalidConfig, err)
	}
	if strings.TrimSpace(account.ClientEmail) == "" || strings.TrimSpace(account.PrivateKey) == "" {
		return nil, fmt.Errorf("%w: client_email and private_key required", ErrInvalidConfig)
	}
	projectID := strings.TrimSpace(cfg.ProjectID)
	if projectID == "" {
		projectID = strings.TrimSpace(account.ProjectID)
	}
	if projectID == "" {
		return nil, fmt.Errorf("%w: project_id required", ErrInvalidConfig)
	}
	key, err := parseRSAPrivateKey(account.PrivateKey)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = defaultFCMHost
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid endpoint %q", ErrInvalidConfig, endpoint)
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = strings.TrimSpace(account.TokenURI)
	}
	if tokenURL == "" {
		tokenURL = defaultToken
	}
	tu, err := url.Parse(tokenURL)
	if err != nil || (tu.Scheme != "http" && tu.Scheme != "https") || tu.Host == "" {
		return nil, fmt.Errorf("%w: invalid token url %q", ErrInvalidConfig, tokenURL)
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("%w: max retries must not be negative", ErrInvalidConfig)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 200 * time.Millisecond
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &FCMSender{
		projectID:   projectID,
		clientEmail: account.ClientEmail,
		privateKey:  key,
		tokenURL:    tokenURL,
		sendURL:     strings.TrimRight(endpoint, "/") + "/v1/projects/" + url.PathEscape(projectID) + "/messages:send",
		client:      client,
		maxRetries:  cfg.MaxRetries,
		backoff:     cfg.RetryBackoff,
		now:         cfg.Now,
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

// Send 发送一条推送。401 会刷新 OAuth token 后重试一次。
func (s *FCMSender) Send(ctx context.Context, msg Message) (Result, error) {
	prepared, err := normalizeMessage(msg)
	if err != nil {
		return Result{}, err
	}
	body, err := s.buildPayload(prepared)
	if err != nil {
		return Result{}, err
	}
	authRetried := false
	attempt := 0
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
		}
		token, err := s.accessToken(ctx)
		if err != nil {
			return Result{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.sendURL, bytes.NewReader(body))
		if err != nil {
			return Result{}, fmt.Errorf("push: build fcm request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(req)
		if err != nil {
			if attempt < s.maxRetries && s.wait(ctx, attempt) {
				attempt++
				continue
			}
			return Result{}, &ProviderError{Provider: "fcm", Message: err.Error()}
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return Result{}, &ProviderError{Provider: "fcm", Status: resp.StatusCode, Message: readErr.Error()}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var payload struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(respBody, &payload)
			return Result{MessageID: payload.Name, Provider: "fcm"}, nil
		}
		if resp.StatusCode == http.StatusUnauthorized && !authRetried {
			authRetried = true
			s.invalidateToken()
			continue
		}
		providerErr := fcmError(resp.StatusCode, respBody)
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < s.maxRetries {
			if s.wait(ctx, attempt) {
				attempt++
				continue
			}
		}
		return Result{}, providerErr
	}
}

func (s *FCMSender) buildPayload(msg Message) ([]byte, error) {
	message := map[string]any{}
	if msg.Token != "" {
		message["token"] = msg.Token
	} else {
		message["topic"] = msg.Topic
	}
	notification := map[string]any{}
	if msg.Title != "" {
		notification["title"] = msg.Title
	}
	if msg.Body != "" {
		notification["body"] = msg.Body
	}
	if msg.ImageURL != "" {
		notification["image"] = msg.ImageURL
	}
	if len(notification) > 0 {
		message["notification"] = notification
	}
	if len(msg.Data) > 0 {
		message["data"] = msg.Data
	}
	android := map[string]any{}
	if msg.HighPriority {
		android["priority"] = "high"
	}
	if msg.Sound != "" {
		android["notification"] = map[string]any{"sound": msg.Sound}
	}
	if len(android) > 0 {
		message["android"] = android
	}
	aps := map[string]any{}
	if msg.Sound != "" {
		aps["sound"] = msg.Sound
	}
	if msg.Badge != nil {
		aps["badge"] = *msg.Badge
	}
	apns := map[string]any{}
	if len(aps) > 0 {
		apns["payload"] = map[string]any{"aps": aps}
	}
	if msg.HighPriority {
		apns["headers"] = map[string]any{"apns-priority": "10"}
	}
	if len(apns) > 0 {
		message["apns"] = apns
	}
	body, err := json.Marshal(map[string]any{"message": message})
	if err != nil {
		return nil, fmt.Errorf("push: marshal fcm payload: %w", err)
	}
	if len(body) > fcmMaxPayload {
		return nil, fmt.Errorf("%w: %d bytes (max %d)", ErrMessageTooLarge, len(body), fcmMaxPayload)
	}
	return body, nil
}

func (s *FCMSender) accessToken(ctx context.Context) (string, error) {
	now := s.now()
	s.mu.Lock()
	if s.cachedToken != "" && now.Before(s.tokenExpiry.Add(-30*time.Second)) {
		token := s.cachedToken
		s.mu.Unlock()
		return token, nil
	}
	s.mu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	now = s.now()
	if s.cachedToken != "" && now.Before(s.tokenExpiry.Add(-30*time.Second)) {
		return s.cachedToken, nil
	}
	token, expiry, err := s.fetchToken(ctx, now)
	if err != nil {
		return "", err
	}
	s.cachedToken = token
	s.tokenExpiry = expiry
	return token, nil
}

func (s *FCMSender) fetchToken(ctx context.Context, now time.Time) (string, time.Time, error) {
	iat := now.Unix()
	exp := iat + 3600
	header := map[string]any{"alg": "RS256", "typ": "JWT"}
	claims := map[string]any{
		"iss":   s.clientEmail,
		"scope": fcmScope,
		"aud":   s.tokenURL,
		"iat":   iat,
		"exp":   exp,
	}
	headerJSON, _ := json.Marshal(header)
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", time.Time{}, fmt.Errorf("push: sign fcm jwt: %w", err)
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("push: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", time.Time{}, &ProviderError{Provider: "fcm-auth", Message: err.Error()}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", time.Time{}, &ProviderError{Provider: "fcm-auth", Status: resp.StatusCode, Message: err.Error()}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", time.Time{}, fcmAuthError(resp.StatusCode, body)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.AccessToken == "" {
		return "", time.Time{}, &ProviderError{Provider: "fcm-auth", Status: resp.StatusCode, Message: "missing access_token"}
	}
	if payload.ExpiresIn <= 0 {
		payload.ExpiresIn = 3600
	}
	return payload.AccessToken, now.Add(time.Duration(payload.ExpiresIn) * time.Second), nil
}

func (s *FCMSender) invalidateToken() {
	s.mu.Lock()
	s.cachedToken = ""
	s.tokenExpiry = time.Time{}
	s.mu.Unlock()
}

func (s *FCMSender) wait(ctx context.Context, attempt int) bool {
	delay := s.backoff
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

func fcmError(status int, body []byte) *ProviderError {
	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)
	code := payload.Error.Status
	if code == "" {
		code = strconv.Itoa(status)
	}
	message := payload.Error.Message
	if message == "" {
		message = strings.TrimSpace(string(body))
		if len(message) > 512 {
			message = message[:512]
		}
	}
	return &ProviderError{Provider: "fcm", Status: status, Code: code, Message: message}
}

func fcmAuthError(status int, body []byte) *ProviderError {
	var payload struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &payload)
	message := payload.ErrorDescription
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	return &ProviderError{Provider: "fcm-auth", Status: status, Code: payload.Error, Message: message}
}
