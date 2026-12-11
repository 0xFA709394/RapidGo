// Package oauth2 实现 OAuth 2.0 授权码登录（含 PKCE、state 防 CSRF、
// token 交换与 userinfo 获取），可直接对接 GitHub、Google 或自定义提供商。
package oauth2

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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

var (
	// ErrState 表示 state 缺失、已使用、已过期或伪造。
	ErrState = errors.New("oauth2: invalid or expired state")
	// ErrProvider 表示提供商返回了 OAuth 错误或非 2xx 响应。
	ErrProvider = errors.New("oauth2: provider error")
	// ErrInvalidConfig 表示客户端配置不完整或非法。
	ErrInvalidConfig = errors.New("oauth2: invalid config")
	// ErrUserInfo 表示 userinfo 响应无法解析或缺少用户标识。
	ErrUserInfo = errors.New("oauth2: invalid userinfo")
)

// AuthStyle 指定 token 端点的客户端认证方式。
type AuthStyle int

const (
	// AuthStylePost 把 client_id/client_secret 放在表单中（GitHub/Google 常用）。
	AuthStylePost AuthStyle = iota
	// AuthStyleBasic 使用 HTTP Basic 认证。
	AuthStyleBasic
)

// Config 配置 OAuth 2.0 客户端。
type Config struct {
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	RedirectURL  string
	Scopes       []string
	AuthStyle    AuthStyle

	HTTPClient *http.Client
	Timeout    time.Duration

	StateStore StateStore
	StateTTL   time.Duration

	// DisablePKCE 关闭 PKCE；机密客户端默认开启，公共客户端必须开启。
	DisablePKCE bool

	UserAgent        string
	ExtraAuthParams  url.Values
	ExtraTokenParams url.Values

	// UserInfoMapper 自定义 userinfo 解析；nil 使用 DefaultUserInfoMapper。
	UserInfoMapper func(body []byte) (*UserInfo, error)
}

// Client 是并发安全的 OAuth 2.0 客户端。
type Client struct {
	clientID     string
	clientSecret string
	authURL      string
	tokenURL     string
	userInfoURL  string
	redirectURL  string
	scopes       []string
	authStyle    AuthStyle
	http         *http.Client
	store        StateStore
	stateTTL     time.Duration
	disablePKCE  bool
	userAgent    string
	extraAuth    url.Values
	extraToken   url.Values
	mapper       func([]byte) (*UserInfo, error)
}

// New 创建 OAuth 2.0 客户端。
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.ClientID) == "" {
		return nil, fmt.Errorf("%w: client id required", ErrInvalidConfig)
	}
	for name, raw := range map[string]string{
		"auth url":     cfg.AuthURL,
		"token url":    cfg.TokenURL,
		"redirect url": cfg.RedirectURL,
	} {
		if !validHTTPURL(raw) {
			return nil, fmt.Errorf("%w: invalid %s %q", ErrInvalidConfig, name, raw)
		}
	}
	if cfg.UserInfoURL != "" && !validHTTPURL(cfg.UserInfoURL) {
		return nil, fmt.Errorf("%w: invalid userinfo url %q", ErrInvalidConfig, cfg.UserInfoURL)
	}
	if cfg.StateTTL <= 0 {
		cfg.StateTTL = 10 * time.Minute
	}
	if cfg.StateTTL > time.Hour {
		return nil, fmt.Errorf("%w: state ttl must not exceed 1h", ErrInvalidConfig)
	}
	if cfg.DisablePKCE && cfg.ClientSecret == "" {
		return nil, fmt.Errorf("%w: public client requires PKCE", ErrInvalidConfig)
	}
	store := cfg.StateStore
	if store == nil {
		store = NewMemoryStateStore(0)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: cfg.Timeout}
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "RapidGo-OAuth2"
	}
	mapper := cfg.UserInfoMapper
	if mapper == nil {
		mapper = DefaultUserInfoMapper
	}
	return &Client{
		clientID:     cfg.ClientID,
		clientSecret: cfg.ClientSecret,
		authURL:      cfg.AuthURL,
		tokenURL:     cfg.TokenURL,
		userInfoURL:  cfg.UserInfoURL,
		redirectURL:  cfg.RedirectURL,
		scopes:       append([]string(nil), cfg.Scopes...),
		authStyle:    cfg.AuthStyle,
		http:         httpClient,
		store:        store,
		stateTTL:     cfg.StateTTL,
		disablePKCE:  cfg.DisablePKCE,
		userAgent:    cfg.UserAgent,
		extraAuth:    cloneValues(cfg.ExtraAuthParams),
		extraToken:   cloneValues(cfg.ExtraTokenParams),
		mapper:       mapper,
	}, nil
}

// AuthOptions 控制单次授权请求。
type AuthOptions struct {
	// ReturnURL 登录完成后前端跳转的相对路径，必须以单个 "/" 开头。
	ReturnURL string
	Scopes    []string
	Prompt    string
	LoginHint string
	Extra     map[string]string
}

// State 保存一次授权流程的服务端上下文，callback 时一次性消费。
type State struct {
	ID        string    `json:"id"`
	Verifier  string    `json:"verifier,omitempty"`
	Nonce     string    `json:"nonce,omitempty"`
	ReturnURL string    `json:"return_url,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AuthCodeURL 生成授权地址并把 state/verifier/nonce 保存到服务端存储。
func (c *Client) AuthCodeURL(ctx context.Context, opts AuthOptions) (string, error) {
	if !validReturnURL(opts.ReturnURL) {
		return "", fmt.Errorf("%w: return url must be a relative path starting with /", ErrInvalidConfig)
	}
	verifier := ""
	challenge := ""
	if !c.disablePKCE {
		var err error
		verifier, err = randomToken(32)
		if err != nil {
			return "", fmt.Errorf("oauth2: generate pkce verifier: %w", err)
		}
		sum := sha256.Sum256([]byte(verifier))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	stateID, err := randomToken(32)
	if err != nil {
		return "", fmt.Errorf("oauth2: generate state: %w", err)
	}
	nonce, err := randomToken(16)
	if err != nil {
		return "", fmt.Errorf("oauth2: generate nonce: %w", err)
	}
	if err := c.store.Save(ctx, State{
		ID:        stateID,
		Verifier:  verifier,
		Nonce:     nonce,
		ReturnURL: opts.ReturnURL,
		ExpiresAt: time.Now().Add(c.stateTTL),
	}); err != nil {
		return "", fmt.Errorf("oauth2: save state: %w", err)
	}

	u, err := url.Parse(c.authURL)
	if err != nil {
		return "", fmt.Errorf("oauth2: parse auth url: %w", err)
	}
	q := u.Query()
	// 先应用扩展参数，再写协议关键参数，避免扩展项覆盖 state/PKCE/redirect_uri。
	for k, v := range c.extraAuth {
		if len(v) > 0 {
			q.Set(k, v[0])
		}
	}
	for k, v := range opts.Extra {
		q.Set(k, v)
	}
	q.Set("response_type", "code")
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", c.redirectURL)
	q.Set("state", stateID)
	scopes := c.scopes
	if len(opts.Scopes) > 0 {
		scopes = opts.Scopes
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	if challenge != "" {
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
	}
	if nonce != "" {
		q.Set("nonce", nonce)
	}
	if opts.Prompt != "" {
		q.Set("prompt", opts.Prompt)
	}
	if opts.LoginHint != "" {
		q.Set("login_hint", opts.LoginHint)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Token 是 token 端点返回结果。
type Token struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int64     `json:"expires_in"`
	Scope        string    `json:"scope"`
	IDToken      string    `json:"id_token"`
	ExpiresAt    time.Time `json:"-"`
}

// CallbackResult 是登录回调的完整结果。
type CallbackResult struct {
	Token     *Token
	User      *UserInfo
	ReturnURL string
	State     State
}

// Exchange 消费 state 并用授权码交换 token，返回 state 以便业务跳回原页面。
func (c *Client) Exchange(ctx context.Context, code, stateID string) (*Token, State, error) {
	code = strings.TrimSpace(code)
	stateID = strings.TrimSpace(stateID)
	if code == "" || stateID == "" || len(stateID) > 256 {
		return nil, State{}, ErrState
	}
	st, ok, err := c.store.Take(ctx, stateID)
	if err != nil {
		return nil, State{}, fmt.Errorf("oauth2: load state: %w", err)
	}
	if !ok || !time.Now().Before(st.ExpiresAt) {
		return nil, State{}, ErrState
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.redirectURL)
	form.Set("client_id", c.clientID)
	if c.authStyle == AuthStylePost && c.clientSecret != "" {
		form.Set("client_secret", c.clientSecret)
	}
	if st.Verifier != "" {
		form.Set("code_verifier", st.Verifier)
	}
	for k, v := range c.extraToken {
		if len(v) > 0 {
			form.Set(k, v[0])
		}
	}
	token, err := c.exchange(ctx, form)
	if err != nil {
		return nil, State{}, err
	}
	return token, st, nil
}

func (c *Client) exchange(ctx context.Context, form url.Values) (*Token, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("oauth2: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.authStyle == AuthStyleBasic {
		req.SetBasicAuth(c.clientID, c.clientSecret)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth2: token request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("oauth2: read token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, providerError(resp.StatusCode, body)
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		IDToken      string `json:"id_token"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		// 少数提供商返回 form-encoded；作为兼容回退。
		if values, perr := url.ParseQuery(string(body)); perr == nil && values.Get("access_token") != "" {
			payload.AccessToken = values.Get("access_token")
			payload.TokenType = values.Get("token_type")
			payload.RefreshToken = values.Get("refresh_token")
			payload.Scope = values.Get("scope")
			payload.ExpiresIn, _ = strconv.ParseInt(values.Get("expires_in"), 10, 64)
		} else {
			return nil, fmt.Errorf("%w: malformed token response", ErrProvider)
		}
	}
	if payload.Error != "" {
		return nil, &Error{Status: resp.StatusCode, Code: payload.Error, Description: payload.ErrorDesc}
	}
	if payload.AccessToken == "" {
		return nil, &Error{Status: resp.StatusCode, Code: "invalid_token_response", Description: "missing access_token"}
	}
	token := &Token{
		AccessToken:  payload.AccessToken,
		TokenType:    payload.TokenType,
		RefreshToken: payload.RefreshToken,
		ExpiresIn:    payload.ExpiresIn,
		Scope:        payload.Scope,
		IDToken:      payload.IDToken,
	}
	if payload.ExpiresIn > 0 {
		token.ExpiresAt = time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second)
	}
	return token, nil
}

// UserInfo 是标准化后的用户信息。
type UserInfo struct {
	ID            string         `json:"id"`
	Username      string         `json:"username,omitempty"`
	Name          string         `json:"name,omitempty"`
	Email         string         `json:"email,omitempty"`
	EmailVerified bool           `json:"email_verified,omitempty"`
	AvatarURL     string         `json:"avatar_url,omitempty"`
	Raw           map[string]any `json:"-"`
}

// UserInfo 使用 access token 获取并解析用户信息。
func (c *Client) UserInfo(ctx context.Context, accessToken string) (*UserInfo, error) {
	if c.userInfoURL == "" {
		return nil, fmt.Errorf("%w: userinfo url not configured", ErrInvalidConfig)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.userInfoURL, nil)
	if err != nil {
		return nil, fmt.Errorf("oauth2: build userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth2: userinfo request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("oauth2: read userinfo response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, providerError(resp.StatusCode, body)
	}
	user, err := c.mapper(body)
	if err != nil {
		return nil, err
	}
	if user == nil || strings.TrimSpace(user.ID) == "" {
		return nil, fmt.Errorf("%w: missing user id", ErrUserInfo)
	}
	return user, nil
}

// Refresh 使用 refresh_token 换取新的 token。刷新响应可能不再返回 refresh_token，
// 调用方应保留原值。
func (c *Client) Refresh(ctx context.Context, refreshToken string) (*Token, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, fmt.Errorf("%w: refresh token required", ErrInvalidConfig)
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", c.clientID)
	if c.authStyle == AuthStylePost && c.clientSecret != "" {
		form.Set("client_secret", c.clientSecret)
	}
	for k, v := range c.extraToken {
		if len(v) > 0 {
			form.Set(k, v[0])
		}
	}
	return c.exchange(ctx, form)
}

// Callback 完成 state 校验、token 交换与 userinfo 获取。
func (c *Client) Callback(ctx context.Context, code, stateID string) (*CallbackResult, error) {
	token, st, err := c.Exchange(ctx, code, stateID)
	if err != nil {
		return nil, err
	}
	user, err := c.UserInfo(ctx, token.AccessToken)
	if err != nil {
		return nil, err
	}
	return &CallbackResult{Token: token, User: user, ReturnURL: st.ReturnURL, State: st}, nil
}

// Error 是提供商返回的 OAuth 错误。
type Error struct {
	Status      int
	Code        string
	Description string
}

func (e *Error) Error() string {
	if e == nil {
		return "oauth2: provider error"
	}
	if e.Description != "" {
		return fmt.Sprintf("oauth2: %s (%d): %s", e.Code, e.Status, e.Description)
	}
	return fmt.Sprintf("oauth2: %s (%d)", e.Code, e.Status)
}

// Unwrap 让 errors.Is(err, ErrProvider) 成立。
func (e *Error) Unwrap() error { return ErrProvider }

func providerError(status int, body []byte) error {
	var payload struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
		Message     string `json:"message"`
	}
	_ = json.Unmarshal(body, &payload)
	code := payload.Error
	if code == "" {
		code = payload.Message
	}
	if code == "" {
		code = strconv.Itoa(status)
	}
	desc := payload.Description
	if desc == "" {
		desc = strings.TrimSpace(string(body))
		if len(desc) > 512 {
			desc = desc[:512]
		}
	}
	return &Error{Status: status, Code: code, Description: desc}
}

// DefaultUserInfoMapper 兼容常见 OAuth/OIDC 字段。
func DefaultUserInfoMapper(body []byte) (*UserInfo, error) {
	var raw map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUserInfo, err)
	}
	user := &UserInfo{Raw: raw}
	user.ID = firstString(raw, "sub", "id", "openid", "unionid", "user_id")
	user.Username = firstString(raw, "login", "username", "preferred_username", "name")
	user.Name = firstString(raw, "name", "display_name", "nickname")
	user.Email = firstString(raw, "email")
	user.AvatarURL = firstString(raw, "avatar_url", "picture", "avatar", "headimgurl")
	if v, ok := raw["email_verified"].(bool); ok {
		user.EmailVerified = v
	}
	if user.ID == "" {
		return nil, fmt.Errorf("%w: missing id/sub", ErrUserInfo)
	}
	return user, nil
}

func firstString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		switch v := raw[key].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return v
			}
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case json.Number:
			return v.String()
		}
	}
	return ""
}

func randomToken(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// validReturnURL 只允许站内相对路径，避免开放重定向。
func validReturnURL(raw string) bool {
	if raw == "" {
		return true
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && !u.IsAbs() && u.Host == ""
}

func cloneValues(in url.Values) url.Values {
	if in == nil {
		return nil
	}
	out := make(url.Values, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}
