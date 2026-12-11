# 大文件分片上传

`uploads` 提供分片上传、断点续传、完整性校验与合并落库，适合视频、安装包、
备份等大文件。最终文件写入 `storage.Store`（本地或 S3），分片暂存在服务端临时目录。

## 初始化

```go
manager, err := uploads.New(uploads.Options{
    Store:     files,                 // storage.Store
    TempDir:   "./data/uploads-tmp",  // 分片临时目录
    MaxSize:   2 << 30,               // 2 GiB
    ChunkSize: 5 << 20,               // 默认分片 5 MiB
    MaxChunks: 100000,
    TTL:       24 * time.Hour,
    KeyPrefix: "uploads",             // 可选，最终对象 key 前缀
    Scanner:   scanner,               // 可选，落库前流式内容校验/病毒扫描
    AllowedTypes: []string{"image/*", "application/pdf"}, // 可选 MIME 白名单
})
if err != nil {
    log.Fatal(err)
}
```

挂载路由（认证/权限由调用方的全局或分组中间件负责）：

```go
if err := manager.Register(router, "/api/uploads"); err != nil {
    log.Fatal(err)
}
```

## HTTP 协议

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/uploads` | 创建会话 |
| GET | `/api/uploads/{id}` | 查询进度/断点续传 |
| PUT | `/api/uploads/{id}/chunks/{index}` | 上传分片（原始字节） |
| POST | `/api/uploads/{id}/complete` | 校验并合并 |
| DELETE | `/api/uploads/{id}` | 取消并清理 |

创建：

```http
POST /api/uploads
Content-Type: application/json

{"size":10485760,"chunk_size":5242880,"filename":"video.mp4","sha256":"..."}
```

响应 `data` 包含 `id`、`key`、`chunk_size`、`total_chunks`、`received`、`next_chunk`、
`expires_at`。分片索引从 0 开始，最后一片长度为 `size - index*chunk_size`。

上传分片：

```http
PUT /api/uploads/{id}/chunks/0
Content-Type: application/octet-stream

<bytes>
```

- 分片大小必须精确匹配，否则返回校验错误；
- 同一分片可重复上传（覆盖），适合网络重试；
- `GET` 返回 `received` 与 `next_chunk`，客户端可断点续传。

完成：

```http
POST /api/uploads/{id}/complete
```

服务端按序合并分片，校验总大小与可选 SHA256，再调用 `storage.Store.Put`。成功后删除
会话与临时分片，返回对象 `key/size`。

## 扩展名白名单

```go
AllowedExts: []string{".png", ".jpg", "pdf"} // 可省略前导点，大小写不敏感
```

配置后 `Create` 即校验 `Filename` 扩展名；不匹配返回 `uploads.ErrUnsupportedExt`。
扩展名可被伪造，应与 MIME 白名单、内容扫描组合使用。未提供 Filename 时会被拒绝。

## MIME 白名单

```go
AllowedTypes: []string{"image/*", "application/pdf"}
```

- 读取合并后文件前 512 字节，使用 `http.DetectContentType` 判断；
- 支持精确类型（`text/plain`）与类型通配（`image/*`）；
- 不匹配返回 `uploads.ErrUnsupportedType`，不写入对象存储；
- 检测基于内容而非扩展名/客户端 Content-Type，可被伪造，应配合内容扫描；
- 白名单为空表示不限制。

## 指标

```go
manager, _ := uploads.New(uploads.Options{
    Store:   files,
    Metrics: metrics.New(cfg.App.Name),
})
```

```text
app_upload_chunks_total{result="ok"} 120
app_upload_chunks_total{result="error"} 1
app_upload_bytes_total 5242880
app_upload_completed_total 30
app_upload_sessions_total{result="created"} 31
app_upload_sessions_total{result="completed"} 30
app_upload_sessions_total{result="aborted"} 1
app_upload_sessions_total{result="expired"} 2
app_upload_sessions_total{result="cleaned"} 3
app_upload_cleanup_runs_total{result="ok"} 1
app_upload_cleanup_removed_total 3
```

- 分片成功/失败计数；
- 成功写入的分片字节数；
- 完成的上传数；
- 失败分片不增加字节数。

## 内容扫描

```go
type Scanner interface {
    Scan(ctx context.Context, r io.Reader) error
}
```

`Complete` 在合并分片后、写入对象存储前调用 Scanner；返回错误时返回
`uploads.ErrScanFailed`，不会写入对象存储。Scanner 应流式读取，避免大文件占用内存；
扫描完成后框架会 Seek 分片重新读取，因此 Scanner 可以只读文件开头（如 magic bytes）。

## 完整性校验

创建时传入 64 位十六进制 SHA256 时，合并阶段会边读边计算；不一致会删除已写入对象、
保留分片供重试，并返回 `ErrChecksum`。

## 错误与状态

- 会话不存在：404；已过期：410（`ErrExpired`）；
- 分片未全部到达：409（`ErrIncomplete`）；
- 分片长度错误/索引越界/校验失败：400；
- 文件过大/分片数过多：400；
- 创建参数非法：400。

`uploads.View.NextChunk == -1` 表示全部分片已到齐。

## 多实例与清理

默认会话存储在进程内、分片在本地临时目录，仅适合单实例。多实例可组合：

```go
redisClient := redisx.NewClient(redisx.Options{Addr: os.Getenv("REDIS_ADDR")})
sessions := uploads.NewRedisSessionStore(redisClient, "uploads:session:")
manager, err := uploads.New(uploads.Options{
    Store:     files,
    Sessions:  sessions,
    TempDir:   "/shared/uploads-tmp", // 所有实例共享的临时目录（NFS/共享卷）
})
janitor, err := uploads.NewJanitor(manager, 10*time.Minute, log)
app.Register(janitor)
```

- `RedisSessionStore` 共享会话元数据；分片仍需共享临时目录或改用对象存储分片方案；
- 同一会话的跨实例并发分片写入仍依赖共享文件系统/外部锁，默认的进程内分片锁只保护
  单实例；
- `Janitor` 定期枚举会话，删除过期会话与临时目录（`Cleanup`）；TTL 仍会在访问时
  惰性检查；
- 临时目录权限 0700，文件名只使用服务端生成的索引，不信任客户端文件名；
- 最终对象 key 会做路径穿越/空段校验，文件名仅作为元数据；
- 多实例部署时给临时目录设置容量上限与独立清理任务，避免共享卷被填满。

## 安全建议

- 上传端点必须鉴权，并限制用户可上传的 key 前缀/大小/类型；
- 合并前校验 SHA256、大小与业务白名单；
- 不要允许客户端指定任意最终 key（除非做租户/用户前缀校验）；
- 大文件处理建议在 Worker/后台任务中执行，避免长请求占用连接；
- 生产环境为临时目录设置容量上限与清理任务，防止磁盘被填满。
