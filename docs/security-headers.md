# 浏览器安全响应头

`middleware.SecurityHeaders` 默认设置 nosniff、X-Frame-Options=DENY、
strict-origin-when-cross-origin 和 X-XSS-Protection=0。`SecurityHeadersWithOptions`
在此基础上增加 CSP、Permissions-Policy 和 HSTS，零配置保持原行为。

## CSP 与权限策略

```go
router.Use(middleware.SecurityHeadersWithOptions(middleware.SecurityOptions{
    ContentSecurityPolicy: "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
    PermissionsPolicy:     "camera=(), microphone=(), geolocation=()",
    FrameOptions:          "DENY",
    ReferrerPolicy:        "no-referrer",
}))
```

CSP 应按页面实际资源精细配置，不要直接复制需要大量 unsafe-inline 的策略。默认未设置
CSP，避免破坏已有内联页面；上线前应逐步迁移到 nonce/hash 或外部脚本并启用严格策略。
Permissions-Policy 默认不修改，需要禁用摄像头、麦克风、定位等能力时显式设置。

配置值包含换行时不会写入，防止响应头注入。业务动态拼接域名、脚本地址前应先校验。

## HSTS

```go
middleware.SecurityHeadersWithOptions(middleware.SecurityOptions{
    HSTS:              true,
    HSTSMaxAge:        365 * 24 * time.Hour,
    IncludeSubDomains: true,
})
```

HSTS 仅用于 HTTPS 生产环境，默认 1 年，可选 includeSubDomains 和 preload。不要在本地
HTTP 或尚未确认全部子域支持 HTTPS 时开启 preload；preload 提交后难以快速撤回。

HSTS 不能替代 TLS 证书校验、Secure Cookie、CSRF、CORS 白名单和 CSP，应组合使用。
API 客户端通常不受这些头影响，但浏览器后台、OAuth 回调和下载页面需要完整策略。
