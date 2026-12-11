# 认证与角色权限

`auth` 包定义 HTTP/gRPC 共用的标准 JWT Claims、认证主体 `Principal` 和授权策略
`Requirement`。标准 Claims 在原有用户 ID 上增加 `roles`、`permissions` 字段；
`middleware.Claims` 保持为它的别名，原有登录代码无需修改。

标准 Claims 优先使用 `uid` 作为用户身份；uid 为空时回退到 JWT 标准 `sub`，便于接入只
签发 sub 的外部身份系统。两者都为空或仅包含空白字符时，ParseToken 返回 401，不再把
无主体 Token 当作已认证。自定义 Claims 仍按自身 PrincipalProvider 实现提供身份。

## 签发带权限的 Token

```go
claims := auth.NewClaims(
    "myapp", "user-42",
    []string{"order-admin"},
    []string{"order:read", "order:write"},
    24*time.Hour,
)
token, err := auth.SignToken(cfg.JWT.Secret, claims)
```

原有 `middleware.SignToken` 仍可签发不带角色权限的普通用户 Token。
`SignToken`、`ParseToken`、`SignTokenWithKeyID` 和 `NewTokenKeyring` 都会拒绝空值或仅含
空白字符的密钥，避免配置遗漏时生成可伪造 Token；生产配置校验仍是第一道防线。

## JWT kid 与密钥轮换

`TokenKeyring` 按 JWT Header 中的 kid 选择验签密钥，适合滚动轮换签名密钥：

```go
keyring, err := auth.NewTokenKeyring(map[string]string{
    "2026-12": os.Getenv("JWT_CURRENT_SECRET"),
    "2026-11": os.Getenv("JWT_PREVIOUS_SECRET"),
})
if err != nil {
    return err
}
token, err := auth.SignTokenWithKeyID("2026-12", os.Getenv("JWT_CURRENT_SECRET"), claims)

api.Use(middleware.JWTWithKeyring(keyring, auth.TokenOptions{}, revoker))
```

浏览器 HttpOnly Cookie 使用 `middleware.JWTCookieWithKeyring(keyring, cookieName, opts,
revoker)`，保持 Bearer 优先、Cookie 兜底和 SameSite=Strict 行为。

gRPC 使用 `NewUnaryJWTWithKeyring` 或 `NewStreamJWTWithKeyring`，参数与现有 Options/
Revoker 接口一致。密钥集合会复制输入 map，构建后可并发使用；缺失或未知 kid 一律返回
未认证，不会退化成任意密钥尝试。Issuer、Audience、Leeway、JTI 撤销和主体校验继续生效。

RefreshManager 可通过 Signer 在续期后继续使用当前 kid 签发 Access Token：

```go
manager, err := auth.NewRefreshManager(auth.RefreshOptions{
    Issuer: "rapidgo", Store: refreshStore,
    Signer: func(claims *auth.Claims) (string, error) {
        return auth.SignTokenWithKeyID("2026-12", currentSecret, claims)
    },
})
```

设置 Signer 后 Secret 可留空；两者都为空会创建失败。Refresh Token 本身是不透明高熵值，
通过 Redis 摘要原子轮换，不需要 JWT 密钥，但续期后的 Access Token 会使用 Signer 指定密钥。

轮换时只使用当前 kid 签发新 Token，验签集合暂时保留旧密钥，待旧 Token 全部过期后再
创建移除旧密钥的新集合。不要把 kid 当密钥本身，也不要把多个候选密钥逐个尝试用于无 kid
Token；无 kid 的既有单密钥 ParseToken/JWT 用法仍可保留并独立迁移。

## HTTP 路由授权

授权中间件必须放在 JWT 认证之后：

```go
admin := api.Group("/admin", middleware.JWT(cfg.JWT.Secret))
admin.GET("/users", handler.ListUsers,
    middleware.RequirePermissions("user:read"))
admin.DELETE("/users/{id}", handler.DeleteUser,
    middleware.RequireRoles("super-admin"))

api.POST("/orders", handler.CreateOrder,
    middleware.JWT(cfg.JWT.Secret),
    middleware.RequirePermissions("order:read", "order:write"))
```

- `RequireRoles`：任一角色匹配即可。
- `RequirePermissions`：必须具备全部列出的权限。
- `RequireAnyPermissions`：至少具备一项列出的权限。
- `Require(auth.Requirement{...})`：组合角色与权限，各组之间为 AND。
- 角色或权限列表中的 `*` 是通配符，可用于超级管理员。

未认证返回 HTTP 401 / 业务码 40100；已认证但权限不足返回 HTTP 403 / 40300。

## gRPC JWT 与按方法授权

```go
grpcServer := grpcx.NewServer(cfg.GRPC, log,
    grpcx.WithUnaryInterceptor(grpcx.NewUnaryJWT(cfg.JWT.Secret)),
    grpcx.WithUnaryInterceptor(grpcx.NewUnaryMethodRequire(map[string]auth.Requirement{
        "/order.v1.OrderService/CreateOrder": {
            Permissions: []string{"order:write"},
        },
        "/order.v1.OrderService/CancelOrder": {
            Roles:       []string{"order-admin"},
            Permissions: []string{"order:write"},
        },
    })),
)
```

客户端仍通过 metadata 发送 `authorization: Bearer <token>`。缺少或无效 Token 返回
`Unauthenticated`，权限不足返回 `PermissionDenied`。`NewUnaryRequire` 可对全部业务方法
使用同一策略；health 探针始终放行。`NewUnaryMethodRequire` 未列出的方法不检查权限，
但全局 `NewUnaryJWT` 仍要求其完成认证。

流式服务使用对应的 `NewStreamJWT`、`NewStreamAPIKey` 和 `NewStreamMethodRequire`，
装配与身份读取见 [gRPC Stream 认证与保护](grpc-stream.md)。

## 自定义 Claims

使用 `middleware.JWTWithClaims` 时，实现 `auth.PrincipalProvider` 即可接入统一授权：

```go
type AppClaims struct {
    TenantID string   `json:"tenant_id"`
    Roles    []string `json:"roles"`
    jwt.RegisteredClaims
}

func (c *AppClaims) Principal() auth.Principal {
    return auth.Principal{UserID: c.Subject, Roles: c.Roles}
}
```

业务处理器可通过 `auth.PrincipalFrom(ctx)` 读取统一身份；标准 HTTP Claims 也可继续
使用 `middleware.ClaimsFrom` 和 `middleware.UserIDFrom`。

## 密码哈希与成本升级

注册或修改密码时使用 `auth.HashPassword`，数据库只保存返回的 bcrypt 哈希：

```go
hash, err := auth.HashPassword(req.Password)
if err != nil {
    return errorsx.New(errorsx.CodeValidation, "invalid password")
}
user.PasswordHash = hash
```

登录时使用 `auth.ComparePassword(hash, req.Password)`。密码不匹配返回
`auth.ErrPasswordMismatch`；哈希损坏返回其他错误。登录端点应对这两种情况统一返回
“账号或密码错误”，避免暴露账号状态，但损坏哈希应记录为内部数据异常。

```go
passwordErr := auth.ComparePassword(user.PasswordHash, req.Password)
if passwordErr != nil {
    return errorsx.New(errorsx.CodeUnauthorized, "invalid credentials")
}
```

注册和改密时可用 `DefaultPasswordPolicy` 统一强度校验（至少 8 个 Unicode 字符，包含
大小写字母和数字），也可通过 `PasswordPolicy` 自定义 MinLength、RequireUpper、RequireLower、
RequireDigit、RequireSymbol：

```go
if err := auth.DefaultPasswordPolicy().Validate(req.Password); err != nil {
    var ruleErr *auth.PasswordRuleError
    if errors.As(err, &ruleErr) {
        return errorsx.New(errorsx.CodeValidation, "password rule: "+ruleErr.Rule)
    }
    return err
}
hash, err := auth.HashPassword(req.Password)
```

配置 `Metrics` 后，策略拒绝会输出 `auth_events_total{event="password_weak"}`；具体规则仍通过
`PasswordRuleError.Rule` 返回。

规则错误通过 `errors.Is(err, auth.ErrWeakPassword)` 和 `PasswordRuleError.Rule` 返回稳定
min_length、upper、lower、digit、symbol、max_72_bytes。bcrypt 上限为 **72 字节**（不是
72 个 Unicode 字符）。HashPassword 保持兼容，不自动强制策略；泄露口令检测仍应由业务
或专用服务完成。生产环境不要记录明文密码，也不要将密码放入 URL 或日志。

防止重复使用最近密码：

```go
history, _ := auth.NewPasswordHistory(redisClient.Raw(), auth.PasswordHistoryOptions{Limit: 5})
if err := history.Check(ctx, userID, newHash); errors.Is(err, auth.ErrPasswordReused) {
    return errorsx.New(errorsx.CodeValidation, "password reused")
}
// 修改成功后记录新哈希
_ = history.Add(ctx, userID, newHash)
```

历史只保存慢哈希结果，按用户摘要分 key，默认保留 5 条/365 天；Redis 故障应 fail-closed。
配置 `Metrics` 后输出 `auth_events_total{event="password_reused"}` 与
`auth_events_total{event="password_changed"}`。

旧系统可提高哈希成本，并在登录成功后透明升级：

```go
needs, err := auth.PasswordNeedsRehash(user.PasswordHash, 12)
if err == nil && needs {
    if newHash, err := auth.HashPasswordWithCost(req.Password, 12); err == nil {
        _ = db.WithContext(ctx).Model(&user).Update("password_hash", newHash).Error
    }
}
```

`HashPasswordWithCost` 会校验成本范围，避免底层库将非法低成本静默替换为默认值。
演示工程的 admin 登录也已改为 bcrypt 哈希比较，默认账号行为保持不变。

## 一次性随机令牌

邮箱验证、密码重置和邀请链接应使用 `auth.RandomToken`，不要使用时间戳、UUID 或
普通伪随机数代替安全令牌。默认生成 256 位随机值，Base64 Raw URL 编码可直接放入链接：

```go
token, err := auth.RandomToken()
if err != nil {
    return err
}
reset := PasswordReset{
    UserID:    user.ID,
    TokenHash: auth.HashToken(token),
    ExpiresAt: time.Now().Add(15 * time.Minute),
}
if err := db.WithContext(ctx).Create(&reset).Error; err != nil {
    return err
}
// 只把明文 token 放入一次性邮件链接，数据库保存 TokenHash。
resetURL := "https://example.com/reset?token=" + url.QueryEscape(token)
```

`RandomTokenSize` 支持 16～64 字节。`HashToken` 使用 SHA-256，适合高熵随机令牌的
数据库唯一索引，**不能用于用户密码**；密码仍必须使用 bcrypt。若已经按记录 ID 取出
令牌，可使用 `VerifyTokenHash(hash, token)` 做常量时间比较。

消费令牌时应在数据库事务中同时检查 `expires_at`、`used_at`，并原子更新 `used_at`；
唯一索引和条件更新可防止两个并发请求同时使用同一个重置链接。令牌过期或使用后应
删除或清理，日志和 analytics 中不要记录完整重置 URL。

## 服务间 API Key

内部服务、开放平台和机器账号可使用 API Key，并与 RBAC 共用 Principal：

```go
key, hash, err := auth.GenerateAPIKey("billing")
// 完整 key 仅此时返回给调用方；数据库保存 hash、服务名、权限、状态和过期时间。
```

生成器使用 256 位随机令牌。`NewStaticAPIKeys` 可创建少量静态服务账号，内部只以摘要
建立索引：

```go
authenticator, err := auth.NewStaticAPIKeys(map[string]auth.Principal{
    os.Getenv("BILLING_API_KEY"): {
        UserID:      "billing-service",
        Roles:       []string{"service"},
        Permissions: []string{"order:read"},
    },
})

api.GET("/internal/orders", handler.ListOrders,
    middleware.APIKey(authenticator),
    middleware.RequirePermissions("order:read"))
```

静态账号需要明确有效期时使用 `NewStaticAPIKeysWithExpiration`，每把 key 可独立设置
ExpiresAt，零值表示不过期：

```go
authenticator, err := auth.NewStaticAPIKeysWithExpiration(map[string]auth.StaticAPIKey{
    os.Getenv("BILLING_API_KEY"): {
        Principal: auth.Principal{UserID: "billing-service", Permissions: []string{"order:read"}},
        ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
    },
})
```

每次认证都会检查过期时间；已过期、未知或空 key 统一返回 ErrInvalidAPIKey，不暴露具体
失效原因。过期时间只决定认证结果，不会主动通知调用方，轮换仍应提前安排。

小规模服务需要不重启轮换时使用 `StaticAPIKeyStore`。它复用 StaticAPIKey 的过期配置，
支持并发安全的 Put 添加/替换和 Revoke 撤销：

```go
store, err := auth.NewStaticAPIKeyStore(map[string]auth.StaticAPIKey{
    oldKey: {Principal: auth.Principal{UserID: "billing-service"}},
})
if err != nil {
    return err
}
authenticator := store.Authenticator()

// 先添加新 key，等待调用方完成切换，再撤销旧 key。
_ = store.Put(newKey, auth.StaticAPIKey{
    Principal: auth.Principal{UserID: "billing-service"},
    ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
})
store.Revoke(oldKey) // 可重复调用。
```

存储只保存摘要，Put/Revoke 对正在进行的认证并发安全。它仍是**进程内**状态，多实例
必须同步轮换每个实例，或改用共享数据库/Redis 的 APIKeyAuthenticator，否则某个节点可能
继续接受已撤销 key。

HTTP 默认读取 `X-API-Key`，可用 `APIKeyHeader` 修改。gRPC 使用相同认证器：

```go
grpcx.NewServer(cfg.GRPC, log,
    grpcx.WithUnaryInterceptor(grpcx.NewUnaryAPIKey(authenticator)),
    grpcx.WithUnaryInterceptor(grpcx.NewUnaryRequire(auth.Requirement{
        Permissions: []string{"order:read"},
    })),
)
```

动态撤销、轮换和过期场景应实现 `auth.APIKeyAuthenticator`，在数据库中用
`auth.HashToken(key)` 查询有效记录并返回服务 Principal。认证成功时 Principal.UserID
必须非空；静态凭据写入和 HTTP/gRPC 中间件都会拒绝空身份，避免把未映射服务账号当作
已认证主体。无效 key 返回 `auth.ErrInvalidAPIKey`，数据库等依赖故障返回原始错误，框架
分别映射为 401/Unauthenticated 和依赖不可用，避免把故障误报成密钥错误。

密钥轮换时可同时激活新旧两把 key，调用方切换后再撤销旧 key。不要在访问日志、
错误信息或 metrics label 中记录完整 key；API Key 是高熵凭证，仍应通过 TLS 传输并
限制权限，而不是替代终端用户 JWT。

## JWT 注销与撤销

标准 `auth.NewClaims` 和 `middleware.SignToken` 现在自动写入唯一 JTI。需要 logout、
封禁或强制下线时，使用 RedisTokenRevoker：

```go
revoker, _ := auth.NewRedisTokenRevoker(redisClient.Raw(), "")
protected := api.Group("/protected",
    middleware.JWTWithRevoker(cfg.JWT.Secret, revoker))
protected.POST("/logout", func(c *httpx.Ctx) error {
    if err := middleware.RevokeCurrentToken(c.R.Context(), revoker); err != nil {
        return err
    }
    return c.OK(map[string]any{"logged_out": true})
})
```

gRPC 使用 `grpcx.NewUnaryJWTWithRevoker(secret, revoker)`。撤销器按 JTI 的 SHA-256
存储带 TTL 的 key，Key 到期自动清理，不需要定时任务。RevokeCurrentToken 使用当前
Claims 的剩余有效期，供 logout 路由直接调用。

启用撤销中间件后，缺少 JTI 的旧 Token 会被拒绝；应先让客户端重新登录。原有
`middleware.JWT` 和 `grpcx.NewUnaryJWT` 不检查撤销列表，行为保持兼容。撤销存储故障
返回 HTTP 503 / gRPC Unavailable，不会误报为 Token 无效，也不会绕过撤销检查。

`SessionRegistry` 进一步支持按用户管理全部会话：

```go
registry, _ := auth.NewSessionRegistry(redisClient.Raw(), revoker, "")
registry = registry.WithRefreshStore(refreshStore)
manager, _ := auth.NewRefreshManager(auth.RefreshOptions{
    Secret: cfg.JWT.Secret, Issuer: cfg.JWT.Issuer,
    Store: refreshStore, Sessions: registry,
})
// Issue/Refresh 会自动登记 Access JTI 和 refresh 摘要，无需手动重复注册。
pair, err := manager.Issue(ctx, userID, roles, permissions)

sessions, _ := registry.Sessions(ctx, userID) // 设备/会话列表，自动清理过期项
_ = registry.Remove(ctx, userID, jti, remainingTTL) // 撤销单个设备
_ = registry.RevokeAll(ctx, userID) // 强制全部下线
```

RevokeAll 使用 Redis WATCH 事务，避免撤销过程中新登录被误删；启用 WithRefreshStore
后会同时撤销 Access JTI 和 refresh 摘要，避免旧 refresh 在全部下线后仍可续期。完成后
允许重新登录。密码修改、角色变更等场景也应撤销旧 Token，避免旧权限在 JWT 过期前继续有效。

## 浏览器 JWT Cookie

浏览器登录可将 JWT 写入 HttpOnly Cookie，API 客户端继续使用 Bearer：

```go
func (h *AuthHandler) Login(c *httpx.Ctx) error {
    token, err := h.issueToken(user)
    if err != nil {
        return err
    }
    middleware.SetTokenCookie(c.W, "", token, h.cfg.TTL, true)
    return c.OK(map[string]any{"token_type": "Cookie"})
}

protected := api.Group("/protected", middleware.JWTCookie(cfg.JWT.Secret, ""))
```

JWTCookie 优先读取 Authorization Bearer，未提供时读取 `rapidgo_token`；可通过第二个
参数改名。SetTokenCookie 默认 Path=/、HttpOnly、SameSite=Strict，ttl<=0 时为会话
Cookie。生产 HTTPS 必须传 secure=true，本地 HTTP 开发可传 false。

需要撤销时使用 `JWTCookieWithRevoker(secret, name, revoker)`，logout 先撤销 JTI 再清除：

```go
if err := middleware.RevokeCurrentToken(c.R.Context(), revoker); err != nil {
    return err
}
middleware.ClearTokenCookie(c.W, "", true)
return c.OK(nil)
```

SameSite=Strict 能降低跨站请求风险，但不能替代完整 CSRF 设计。写接口可接入
[签名双提交 CSRF 中间件](csrf.md)，并在跨子域等场景增加 Origin 校验。敏感操作不要
仅依赖 Cookie 持久保存长期 JWT；优先短期 access token + 可撤销会话。

## Access / Refresh Token 续期

`auth.RefreshManager` 提供短期 Access Token 与长期一次性 Refresh Token。默认 Access
15 分钟、Refresh 30 天，refresh 仅以 SHA-256 摘要保存。

```go
store, _ := auth.NewRedisRefreshStore(redisClient.Raw(), "")
manager, _ := auth.NewRefreshManager(auth.RefreshOptions{
    Secret: cfg.JWT.Secret, Issuer: cfg.JWT.Issuer,
    AccessTTL: 15 * time.Minute, RefreshTTL: 30 * 24 * time.Hour,
    Store: store,
})

// 登录成功：
pair, err := manager.Issue(ctx, userID, roles, permissions)

// 续期：
nextPair, err := manager.Refresh(ctx, req.RefreshToken)
```

Refresh 返回新的 Access 和 Refresh，旧 refresh 立即失效。Redis Lua 原子读取并删除，
多个并发刷新只有一个能成功；复用、过期或撤销统一返回 `ErrInvalidRefreshToken`。

Redis 存储会额外保留已消费 refresh 的短期标记：再次使用旧 token 返回
`ErrRefreshTokenReuse`（同时匹配 `ErrInvalidRefreshToken`），并自动
`RevokeAll` 该用户会话，降低 token 被盗后的持续利用风险。自定义 `RefreshStore`
需自行实现等价的复用检测。

配置 `RefreshOptions.Metrics` 后输出：

```text
app_auth_events_total{event="refresh_rotated"} 100
app_auth_events_total{event="refresh_reuse"} 1
```
角色与权限保存在主体记录中，轮换时自动延续；权限被修改时应撤销旧会话后重新登录。

logout 或强制下线：

```go
_ = manager.Revoke(ctx, refreshToken)
_ = accessRevoker.Revoke(ctx, accessJTI, remainingAccessTTL)
```

Refresh 撤销与 Access 撤销是两套状态，需要同时处理。生产环境建议 Access 使用短期
Bearer/HttpOnly Cookie，Refresh 使用独立 Secure HttpOnly Cookie 或安全设备存储，不要把
长期 refresh 放入 localStorage。消费旧 refresh 后若签发新 token 遇到基础设施故障，
客户端可能需要重新登录，应记录错误并告警。

`RefreshStore` 可替换为数据库实现，但 Consume 必须是原子一次性操作。不要让两个节点
通过“先查后删”的非原子流程轮换，否则旧 refresh 可被并发复用。

## TOTP 二次验证

`auth` 支持 RFC 6238 TOTP，可接入 Google Authenticator、Microsoft Authenticator 等。

```go
secret, err := auth.NewTOTPSecret() // 160 位 Base32 密钥，只在绑定流程展示一次。
uri, err := auth.TOTPProvisioningURL(secret, auth.TOTPOptions{
    Issuer: "MyApp", AccountName: user.Email,
})
// 将 uri 生成二维码，让用户用认证器扫描。
```

验证登录第二阶段：

```go
err := auth.VerifyTOTP(user.TOTPSecret, req.Code, time.Now(), auth.TOTPOptions{
    Digits: 6, Period: 30 * time.Second, Skew: 1,
})
if errors.Is(err, auth.ErrInvalidTOTP) {
    return errorsx.New(errorsx.CodeUnauthorized, "invalid verification code")
}
// 密码和 TOTP 均通过后再 Issue Token Pair。
```

默认 6 位、30 秒、前后 1 个周期，支持 8 位和 Skew=0。服务与手机应保持 NTP 时间同步，
不要把 Skew 调得过大。Base32 解码忽略空格和连字符，生成与验证都使用常量时间比较。

TOTP secret 是可生成有效验证码的凭证，数据库应使用应用级加密或密钥管理系统保存，
不能像密码哈希一样视为不可逆。认证器丢失后的恢复码可使用 `GenerateRecoveryCodes` 生成，
只保存返回的摘要，每枚恢复码只能原子消费一次：

```go
codes, hashes, _ := auth.GenerateRecoveryCodes(8)
store, _ := auth.NewRedisRecoveryCodeStore(redisClient.Raw(), "")
_ = store.Save(ctx, hashes, 30*24*time.Hour)

// 恢复登录时，原子消费一枚；重复使用后返回 ErrInvalidRecoveryCode。
err := auth.ConsumeRecoveryCode(ctx, store, req.RecoveryCode)
```

恢复码明文只展示一次，使用后可撤销并重新生成；`RevokeRecoveryCode` 支持主动作废。
并发消费由 Redis Lua 保证最多一个请求成功。

验证码接口必须按用户+IP 限流并记录失败次数，不能依赖 6 位动态码本身防暴力尝试。
TOTP 使用 SHA1 是协议规定，不是用 SHA1 替代 bcrypt 存储密码。密码修改、重置或解绑
二次验证前应重新验证身份并撤销全部现有会话。

## 登录失败锁定

`auth.LoginGuard` 使用 Redis 在多实例间共享失败计数和临时锁定，默认 5 次、窗口与锁定
均 15 分钟：

```go
guard, _ := auth.NewLoginGuard(redisClient.Raw(), auth.LoginGuardOptions{
    MaxAttempts: 5, Window: 15 * time.Minute, Lockout: 15 * time.Minute,
})

func login(c *httpx.Ctx) error {
    key := req.Username + "|" + middleware.ClientIP(c.R)
    if err := guard.Check(c.R.Context(), key); err != nil {
        var lockErr *auth.LoginLockError
        if errors.As(err, &lockErr) {
            c.W.Header().Set("Retry-After", strconv.Itoa(int(lockErr.RetryAfter.Seconds())))
            return errorsx.New(errorsx.CodeTooManyRequests, "too many login attempts")
        }
        return err
    }
    if !validPasswordAndTOTP(req) {
        if err := guard.Fail(c.R.Context(), key); err != nil {
            return err
        }
        return errorsx.New(errorsx.CodeUnauthorized, "invalid credentials")
    }
    if err := guard.Succeed(c.R.Context(), key); err != nil {
        return err
    }
    return issueTokenPair(c)
}
```

达到阈值后锁定，后续 Check/Fail 都返回 `LoginLockError{RetryAfter}`；到期自动解锁。
只有密码和 TOTP 全部通过后才 Succeed 清零，避免仅密码第一阶段通过就重置防暴力计数。
用户 ID 经 SHA-256 组成 key，不会在 Redis 中暴露登录名。

建议同时使用“账号+IP”和独立 IP 限流，兼顾分布式尝试与恶意锁定他人账号的风险。
登录锁定不能替代 RedisRateLimit、MFA 和密码强度策略。Redis 故障默认 fail-closed，
Check/Fail/Succeed 都返回错误；显式 `FailOpen: true` 时跳过锁定以可用性优先，应配合
Redis 告警，避免长期无保护运行。

登录守卫指标：

```go
guard, _ := auth.NewLoginGuard(redisClient.Raw(), auth.LoginGuardOptions{
    Metrics: metrics.New(cfg.App.Name),
})
```

```text
app_auth_events_total{event="failed"} 3
app_auth_events_total{event="locked"} 1
app_auth_events_total{event="succeeded"} 100
app_auth_events_total{event="error"} 0
```

### TOTP 重放保护

`VerifyTOTP` 本身只校验时间窗。生产登录建议使用 Redis 守卫，确保同一时间步只能成功一次：

```go
guard, _ := auth.NewTOTPGuard(redisClient.Raw(), "")
if err := guard.Verify(ctx, userID, secret, code, time.Now(), auth.TOTPOptions{}); err != nil {
    if errors.Is(err, auth.ErrTOTPReplay) {
        securityEvent("totp_replay")
    }
    return err
}
```

key 由用户 ID 摘要 + 时间步组成，TTL 覆盖前后 Skew 窗口；Redis 故障返回错误（fail-closed）。

配置 `WithMetrics` 后输出：

```text
app_auth_events_total{event="totp_verified"} 100
app_auth_events_total{event="totp_replay"} 1
```

## 多租户身份

标准 Claims 和 Principal 支持可选 `tenant_id`，单租户请求为空，不影响原有 API：

```go
claims := auth.NewTenantClaims(cfg.JWT.Issuer, tenant.ID, user.ID,
    []string{"admin"}, []string{"order:read"}, time.Hour)
token, err := auth.SignToken(cfg.JWT.Secret, claims)

// 或使用续期管理器：
pair, err := manager.IssueTenant(ctx, tenant.ID, user.ID, roles, permissions)
```

Handler 中读取并强制数据隔离：

```go
tenantID := auth.TenantIDFrom(c.R.Context())
if tenantID == "" {
    return errorsx.New(errorsx.CodeForbidden, "tenant required")
}
list, total, err := repo.List(c.R.Context(), page, size,
    func(q *gorm.DB) *gorm.DB { return q.Where("tenant_id = ?", tenantID) })
```

Refresh 轮换会保留 TenantID，HTTP/gRPC 共用 Principal，审计事件也包含 tenant_id。
tenant_id 必须由服务端可信认证流程写入，不能直接接受客户端 Query/Header 作为过滤条件。
跨租户管理员权限应使用独立角色和显式授权，不要通过客户端修改租户声明。
复杂场景（每租户不同角色、数据库隔离、行级权限）可在自定义 Claims 中增加租户角色表。

### 强制租户边界

除了 Handler 手动检查，也可直接在路由和拦截器上强制：

```go
tenantRoutes := api.Group("/tenants/{tenant}",
    middleware.JWTCookie(cfg.JWT.Secret, ""),
    middleware.RequireTenantParam("tenant"))
tenantRoutes.GET("/orders", handler.ListOrders)

// 无路径租户参数时，可在认证后的路由组使用 middleware.RequireTenant()。
```

RequireTenantParam 要求路径参数与 Principal.TenantID 完全一致；无身份返回 401，空租户或
跨租户返回 403。gRPC 使用 `NewUnaryRequireTenant` 和 `NewStreamRequireTenant`，health
自动放行。拦截器之后仍需在 SQL/Repo 条件中实际应用 tenant_id，身份检查本身不会改变
数据库查询。

## Issuer、Audience 与时钟误差校验

默认 JWT 校验只验证签名和有效期，保持兼容。生产环境建议通过 TokenOptions 同时限制
发行方和目标服务：

```go
opts := auth.TokenOptions{
    Issuer:   "myapp",
    Audience: "order-service",
    Leeway:   5 * time.Second,
}

// 正确签发：
claims := auth.NewClaimsWithAudience("myapp", "order-service", userID, roles, permissions, time.Hour)
token, _ := auth.SignToken(cfg.JWT.Secret, claims)

// HTTP：
protected := api.Group("/protected", middleware.JWTWithOptions(cfg.JWT.Secret, opts, revoker))

// gRPC unary / stream：
grpcx.WithUnaryInterceptor(grpcx.NewUnaryJWTWithOptions(cfg.JWT.Secret, opts, revoker))
grpcx.WithStreamInterceptor(grpcx.NewStreamJWTWithOptions(cfg.JWT.Secret, opts, revoker))
```

Issuer 不匹配、Audience 不匹配或超过有效期的 Token 都会被拒绝。revoker 传 nil 表示不
启用撤销列表；需要撤销时仍传统一 TokenRevoker。Leeway 只用于缓解服务端与客户端少量
时钟偏差，建议保持数秒到一分钟，不能用大 Leeway 延长会话或忽略时间同步问题。

## 邮箱数字验证码

`VerificationManager` 提供注册、密码重置和换绑邮箱的 6 位数字验证码，默认 10 分钟有效，
摘要有 TTL 且只能原子消费一次：

```go
store, _ := auth.NewRedisVerificationStore(redisClient.Raw(), "")
codes, _ := auth.NewVerificationManager(store, 10*time.Minute)

code, err := codes.Issue(ctx, auth.VerificationRegistration, user.ID)
if err != nil {
    return err
}
_ = sender.Send(ctx, mailer.Message{
    To: []string{user.Email}, Subject: "Your verification code",
    Text: fmt.Sprintf("Your code is %s, valid for 10 minutes.", code),
})

userID, err := codes.Verify(ctx, auth.VerificationRegistration, req.Code)
```

`VerificationPasswordReset`、`VerificationEmailChange` 使用独立命名空间，不能跨用途复用。
Verify 返回对应用户 ID；已使用、撤销、过期、错误用途或错误码统一返回
`ErrInvalidVerificationCode`。Revoke 支持主动作废。

验证码只有 6 位数字，必须配合 `LoginGuard` 或 `RedisRateLimit` 限制用户+IP 尝试次数，
并记录失败和告警，不能依赖摘要防止在线暴力枚举。重发会自动作废该用户在该用途下的
旧验证码，`RevokeAll` 也可主动全部作废。不要在日志、审计或邮件追踪参数中记录完整
验证码。密码重置成功后还应撤销全部现有会话。
