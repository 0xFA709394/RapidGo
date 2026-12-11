# OAuth 2.0 登录

`oauth2` 包实现标准授权码流程（Authorization Code + PKCE），覆盖授权地址生成、
state 防 CSRF、code 换 token、token 刷新与 userinfo 获取，内置 GitHub / Google 预设，
也可对接任意标准 OAuth 提供商。

## 快速开始

```go
client, err := oauth2.New(oauth2.GitHub(
    os.Getenv("GITHUB_CLIENT_ID"),
    os.Getenv("GITHUB_CLIENT_SECRET"),
    "https://api.example.com/auth/github/callback",
))
if err != nil {
    log.Fatal(err)
}

// 1. 跳转授权页
func (h *AuthHandler) Redirect(c *httpx.Ctx) error {
    url, err := h.OAuth.AuthCodeURL(c.R.Context(), oauth2.AuthOptions{
        ReturnURL: c.Query("next"), // 必须是 / 开头的站内相对路径
    })
    if err != nil {
        return err
    }
    return c.Redirect(http.StatusFound, url)
}

// 2. 回调
func (h *AuthHandler) Callback(c *httpx.Ctx) error {
    res, err := h.OAuth.Callback(c.R.Context(), c.Query("code"), c.Query("state"))
    if err != nil {
        if errors.Is(err, oauth2.ErrState) {
            return errorsx.New(errorsx.CodeUnauthorized, "login state expired")
        }
        return err
    }
    // res.User.ID / Username / Email / AvatarURL 由 userinfo 标准化而来
    user, err := h.Users.FindOrCreateByOAuth(c.R.Context(), "github", res.User)
    if err != nil {
        return err
    }
    pair, err := h.Refresh.Issue(c.R.Context(), user.ID, nil, nil) // auth.RefreshManager
    if err != nil {
        return err
    }
    return c.OK(map[string]any{
        "access_token":  pair.AccessToken,
        "refresh_token": pair.RefreshToken,
        "return_url":    res.ReturnURL,
    })
}
```

`AuthCodeURL` 会生成随机 state、PKCE verifier/nonce 并保存到 `StateStore`；
`Callback` 一次性消费 state，校验过期后才会发起 token 请求，重放回调返回
`ErrState`。授权地址中只出现 `code_challenge`，verifier 始终留在服务端。

## 配置

```go
type Config struct {
    ClientID     string
    ClientSecret string
    AuthURL      string
    TokenURL     string
    UserInfoURL  string
    RedirectURL  string
    Scopes       []string
    AuthStyle    AuthStyle // AuthStylePost（默认）或 AuthStyleBasic

    StateStore StateStore // 默认 MemoryStateStore；多实例用 Redis
    StateTTL   time.Duration // 默认 10m，上限 1h
    DisablePKCE bool        // 机密客户端可关闭；公共客户端必须开启

    Timeout    time.Duration
    HTTPClient *http.Client
    UserAgent  string

    ExtraAuthParams  url.Values
    ExtraTokenParams url.Values
    UserInfoMapper   func([]byte) (*UserInfo, error)
}
```

- `AuthStylePost`：`client_id/client_secret` 放在表单，适配 GitHub/Google。
- `AuthStyleBasic`：使用 HTTP Basic 认证。
- 公共客户端（无 `ClientSecret`）+ `DisablePKCE=true` 会在 `New` 时被拒绝。
- `ExtraAuthParams` / `AuthOptions.Extra` 先写入，协议关键参数（state、redirect_uri、
  PKCE challenge 等）最后写入，扩展项无法覆盖安全字段。

## state 存储

单实例默认内存存储；多实例或需要重启后仍可完成回调时使用 Redis：

```go
client, err := oauth2.New(oauth2.Config{
    // ...
    StateStore: oauth2.NewRedisStateStore(cacheClient.Raw(), "oauth2:state:"),
})
```

`StateStore` 接口只有 `Save` / `Take`，`Take` 必须原子读取并删除。
内置实现：`MemoryStateStore`、`RedisStateStore`（GETDEL，要求 Redis 6.2+）。

## 提供商预设

```go
oauth2.GitHub(clientID, clientSecret, redirectURL) // read:user / user:email
oauth2.Google(clientID, clientSecret, redirectURL) // openid / email / profile
```

GitHub 用户未公开邮箱时 `User.Email` 可能为空，需要额外调用 `/user/emails`；
Google 需要 refresh token 时，在 `ExtraAuthParams` 中设置 `access_type=offline` 与
`prompt=consent`。

自定义提供商只需给出四个 URL；userinfo 字段不标准时通过 `UserInfoMapper`
把原始 JSON 映射为 `UserInfo`：

```go
UserInfoMapper: func(body []byte) (*oauth2.UserInfo, error) {
    var raw struct {
        OpenID string `json:"openid"`
        Name   string `json:"nickname"`
    }
    if err := json.Unmarshal(body, &raw); err != nil {
        return nil, err
    }
    return &oauth2.UserInfo{ID: raw.OpenID, Name: raw.Name}, nil
}
```

## Token 刷新

```go
token, err := client.Refresh(ctx, stored.RefreshToken)
if err != nil { ... }
if token.RefreshToken != "" {
    stored.RefreshToken = token.RefreshToken
}
```

部分提供商刷新响应不返回新 refresh token，调用方应保留原值。

## 错误处理

| 错误 | 含义 |
|---|---|
| `ErrState` | state 缺失、过期、已使用或伪造；应引导用户重新登录 |
| `ErrProvider` | 提供商返回 OAuth 错误或非 2xx；可用 `errors.As` 取 `*oauth2.Error` 的 `Code/Description/Status` |
| `ErrUserInfo` | userinfo 无法解析或缺少用户 ID；可用自定义 Mapper 适配 |
| `ErrInvalidConfig` | 配置非法或缺少必要参数 |

```go
var pe *oauth2.Error
if errors.As(err, &pe) {
    log.Warn("oauth provider error", "code", pe.Code, "status", pe.Status)
}
```

## 安全建议

- 生产环境必须使用 HTTPS；回调地址固定并登记到提供商控制台。
- 不要把 `state`、`code`、`access_token`、`refresh_token` 写入日志。
- `ReturnURL` 只允许站内相对路径（禁止 `//`、绝对 URL 与反斜杠），防止开放重定向。
- 回调成功后按 provider + user ID 绑定本地账号；不要直接信任 userinfo 中的邮箱作为
  账号唯一标识，除非提供商已验证（`EmailVerified`）。
- state 存储与 token 刷新建议接入 Redis；刷新失败应清除本地会话并重新登录。
- 授权码换 token 只能在后端执行，client_secret 不得下发到浏览器。
