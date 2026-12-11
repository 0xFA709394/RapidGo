# CORS 跨域策略

`middleware.CORSWithOptions` 支持 Origin 白名单、方法、请求头、凭据、暴露头和预检缓存，
并校验 Access-Control-Request-Method/Headers。原 `CORS` API 保持兼容。

## 生产白名单示例

```go
router.Use(middleware.CORSWithOptions(middleware.CORSOptions{
    AllowOrigins:     []string{"https://app.example.com", "https://admin.example.com"},
    AllowMethods:     []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete},
    AllowHeaders:     []string{"Authorization", "Content-Type", "X-CSRF-Token", "X-Request-ID"},
    ExposeHeaders:    []string{"X-Request-ID"},
    AllowCredentials: true,
    MaxAge:           10 * time.Minute,
}))
```

预检通过返回 204 和 Max-Age；Origin、请求方法或请求头不允许返回 403。普通请求仅在
Origin 匹配时返回 Allow-Origin，Expose-Headers 允许浏览器 JS 读取指定响应头。
Vary 会合并 Origin、Access-Control-Request-Method、Access-Control-Request-Headers，避免
覆盖 gzip 等其他 Vary。

## 凭据与默认值

- AllowOrigins 为空或包含 `*` 时反射请求 Origin（不使用字面 `*`），
  因此可与 `Allow-Credentials` 安全组合；实际请求默认不发送 Allow-Credentials。
- 原 `CORS(origins)` 保留 Allow-Credentials=true 及原默认方法/Header，避免破坏现有项目；
  Demo 和 rapidgo new 生成的项目已改用 CORSWithOptions，默认不开放凭据。
- 生产环境使用 Cookie 时必须明确少数可信 Origin，不要任意反射 Origin 并开启凭据。
- AllowCredentials=true 与任意 Origin 同时开放会让第三方网站携带用户 Cookie 调用 API，
  应配合严格 CORS、CSRF、SameSite 和权限检查。

Bearer-only API 可按需关闭凭据，但不要将 Authorization 暴露给不可信站点。预检缓存时间
不宜过长，方法、域名或权限变更后需要客户端重新预检。CORS 是浏览器限制，不是服务端
鉴权，所有接口仍必须执行 JWT/API Key 和 RBAC。
