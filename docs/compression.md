# HTTP gzip 响应压缩

`middleware.Compress` 根据客户端 Accept-Encoding 压缩 JSON、文本、XML、JavaScript、
SVG、WASM 等响应，减少网络传输量。小响应和二进制内容不做无谓压缩。

## 接入

```go
router.Use(middleware.Compress(middleware.CompressionOptions{
    MinSize: 1024,
    Level:   gzip.DefaultCompression,
}))
```

MinSize 默认 1024 字节，Level 默认 gzip.DefaultCompression。中间件只缓冲到压缩阈值，
决定后立即写出，不会为整个大响应额外分配完整副本。压缩时移除 Content-Length，
使用 chunked/流式传输，并设置 Content-Encoding: gzip。

响应始终添加 `Vary: Accept-Encoding`，包括未请求 gzip 的响应，防止共享缓存混用压缩
和未压缩版本。支持 gzip 通配符和 q=0 拒绝；已有 Content-Encoding 的响应不会重复压缩。

## 流式与二进制

以下情况不压缩：

- 小于 MinSize 的响应。
- 图片、视频、ZIP 等不可压缩或已压缩类型。
- 204、304 等非正文状态。
- SSE：Ctx.SSE 立即 Flush，提前固定为未压缩流式响应。
- WebSocket Upgrade/Hijack。
- 客户端未接受 gzip 或声明 q=0。

FlushError 会先刷新当前缓冲和 gzip 状态，与现有 Timeout、Recovery、SSE 兼容。
CSV 超过阈值后作为文本会自动压缩，适合大型报表。

## 部署注意事项

如果 Nginx、CDN 或网关已经压缩，应避免多层重复开启；服务端会尊重已有
Content-Encoding，但最好明确由一层负责。压缩使用 CPU，应根据响应大小、命中率和
实例资源选择 Level，不要盲目使用最高压缩级别。

包含动态秘密和攻击者可控反射内容的 TLS 响应需要评估压缩侧信道风险，敏感接口可
不挂载压缩中间件。压缩不改变 JSON 和业务错误格式，客户端只需遵循标准 HTTP 解压。
