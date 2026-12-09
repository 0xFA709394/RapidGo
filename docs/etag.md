# ETag 与 304 缓存协商

`middleware.ETag` 为 GET/HEAD 的 2xx 响应计算 SHA-256 强 ETag，客户端下次携带
If-None-Match 且内容未变化时返回 304，减少响应传输。

## 接入

```go
router.Use(middleware.Compress(middleware.CompressionOptions{}))
router.Use(middleware.ETag(1 << 20))
```

ETag 放在 Compression 内层时，摘要基于压缩前内容，同一资源在 gzip/identity 两种
编码下保持一致，Vary 仍由压缩中间件负责。默认最多缓冲 1 MiB；超过阈值会立即切换
为直接流式写出，不再生成 ETag，也不会截断响应。

首次响应：

```text
HTTP/1.1 200 OK
ETag: "9b3f..."
```

后续请求：

```text
If-None-Match: W/"9b3f..."
```

内容未变化时返回 `304 Not Modified`、保留 ETag 且 Body 为空。支持逗号列表、W/ 弱形式
和 `*`。Handler 已设置 ETag 时保留其值，不覆盖业务版本策略。POST/PUT/PATCH/DELETE
不处理，避免把缓存协商误用于写操作。

## 流式与错误响应

提前 Flush、SSE、Hijack 和超大响应直接透传，不生成 ETag。仅 2xx（204 除外）计算和
比较，4xx/5xx 不返回 304。中间件不修改 Cache-Control，也不意味着响应可以被公开缓存。

## 缓存与权限边界

ETag 只判断内容是否变化，不处理权限和缓存共享策略：

- 用户私有响应应设置合适的 `Cache-Control: private` 或 no-store，避免共享缓存串数据。
- 租户过滤必须在 Handler 中执行，不能依赖 URL 相同但用户不同的 ETag 做权限判断。
- 内容包含实时字段时每次都会生成新摘要，需要业务版本号才能有效利用 304。
- 大文件下载应使用存储层/CDN 的 ETag、Range 和签名 URL，不要通过本中间件全量缓冲。
