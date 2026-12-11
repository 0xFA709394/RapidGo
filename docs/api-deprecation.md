# API 版本弃用

`httpx/middleware.Deprecated` 用于标记旧 API 版本进入弃用期，并可通过 `Sunset`
在截止时间后自动拒绝请求。

## 用法

```go
v1 := r.Group("/api/v1", middleware.Deprecated(middleware.DeprecationOptions{
    Version:    "v1",
    Sunset:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
    Link:       "https://docs.example.com/migrate/v2",
    Message:    "v1 已下线，请迁移到 v2",
    RejectAfterSunset: true,
}))
v1.GET("/users", handler.ListUsersV1)

v2 := r.Group("/api/v2")
v2.GET("/users", handler.ListUsersV2)
```

## 响应头

| Header | 说明 |
|---|---|
| `Deprecation` | 零值 `DeprecatedAt` 时为 `true`；否则为 `@<unix 秒>` |
| `Sunset` | RFC 8594 截止时间（HTTP-date） |
| `Link` | `<文档地址>; rel="deprecation"` |
| `X-API-Version` | 可选版本标识 |

`Link`/`Version` 包含 CR/LF/NUL 时会被忽略，防止 Header 注入。

## Sunset 后拒绝

`RejectAfterSunset: true` 且当前时间晚于 `Sunset` 时：

- 返回 HTTP 410 Gone；
- 统一响应体 `{"code":41000,"msg":"v1 已下线...","data":null}`；
- 业务 Handler 不会执行。

`errorsx.CodeGone` 映射 HTTP 410、gRPC NotFound，便于客户端统一处理。
未设置 `Sunset` 时不会拒绝，仅发送弃用头。

## 迁移建议

1. 先发布弃用头并公告截止日期，给客户端留足迁移时间；
2. 监控旧版本调用量与客户端分布，必要时联系重点调用方；
3. 截止后开启 `RejectAfterSunset`，保留 410 提示与迁移文档链接；
4. 不要直接删除旧路由而不给提示，避免调用方收到 404 难以排查；
5. OpenAPI 中给旧接口标记 `deprecated: true`（`openapi.Operation.Deprecated`），
   并在文档中链接迁移指南。

## 示例响应

```http
HTTP/1.1 200 OK
Deprecation: true
Sunset: Thu, 31 Dec 2026 00:00:00 GMT
Link: <https://docs.example.com/migrate/v2>; rel="deprecation"
X-API-Version: v1
```
