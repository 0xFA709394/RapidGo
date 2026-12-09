# CSRF 双提交防护

`middleware.CSRF` 为 JWT Cookie 等浏览器认证提供写接口保护，采用签名双提交模式：
Cookie 与 X-CSRF-Token 必须一致，令牌本身还包含随机值、时间戳和 HMAC-SHA256 签名。

## 签发令牌

登录页或初始化接口写入 CSRF Cookie：

```go
token, err := middleware.SetCSRFCookie(c.W, os.Getenv("CSRF_SECRET"), "", 8*time.Hour, true)
if err != nil {
    return err
}
return c.OK(map[string]string{"csrf_token": token})
```

Cookie 默认名 `rapidgo_csrf`、Path=/、SameSite=Strict，**故意不设置 HttpOnly**，因为前端
需要读取并放入 Header。生产 HTTPS 必须传 secure=true。CSRF_SECRET 应独立于 JWT_SECRET，
存放在环境变量或密钥管理系统。

前端每次写请求同时携带：

```javascript
const token = getCookie('rapidgo_csrf');
fetch('/api/v1/orders', {
  method: 'POST',
  headers: {'Content-Type': 'application/json', 'X-CSRF-Token': token},
  body: JSON.stringify(input),
});
```

## 中间件装配

```go
protected := api.Group("/protected",
    middleware.JWTCookie(cfg.JWT.Secret, ""),
    middleware.CSRF(os.Getenv("CSRF_SECRET"), middleware.CSRFOptions{
        CookieName: "rapidgo_csrf",
        HeaderName: "X-CSRF-Token",
        TTL:        8 * time.Hour,
    }),
)
```

GET、HEAD、OPTIONS、TRACE 自动放行；POST、PUT、PATCH、DELETE 等写方法要求 Cookie
与 Header 完全匹配且签名有效，失败返回 HTTP 403 / CodeForbidden。过期和过远未来时间
均拒绝，HMAC 使用常量时间比较。

## 安全边界

双提交依赖浏览器同源策略：攻击者无法跨域读取 Cookie 或设置自定义 Header，但可写
子域、XSS、恶意浏览器扩展可能削弱该假设。仍需输出编码、CSP、严格 Cookie Domain 和
输入校验，不能把 CSRF 令牌当作 XSS 防护。

Bearer-only API 不自动携带 Cookie，通常不需要 CSRF 中间件；Cookie 认证才应启用。
SameSite=Strict 是额外防线，不替代签名令牌。登录、密码修改、支付等关键操作建议使用
短期令牌、撤销列表和必要的二次确认。
