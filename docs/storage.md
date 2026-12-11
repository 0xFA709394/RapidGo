# 对象存储与文件上传

`storage.Store` 统一对象写入、流式读取、删除和公开 URL，业务代码不需要直接拼接
文件路径。内置 `storage.Local` 本地驱动与 `storage/s3` S3 兼容驱动（Amazon S3、
MinIO、OSS S3 模式），后者支持 SigV4 签名、列表与预签名下载 URL，详见
[docs/s3.md](s3.md)。

## 初始化本地存储

```go
files, err := storage.NewLocal(storage.LocalOptions{
    Root:     "./data/uploads",
    BaseURL:  "https://cdn.example.com/uploads",
    MaxBytes: 32 << 20,
})
```

Root 会自动创建。MaxBytes 默认 32 MiB，目录和文件权限默认分别为 0755、0644，
可通过 `DirectoryMode`、`FileMode` 调整。未配置 BaseURL 时调用 PublicURL 返回
`ErrPublicURLUnsupported`；私有文件可不公开 URL，而是经鉴权接口调用 Get 流式返回。

## 接收 multipart 上传

```go
func (h *FileHandler) Upload(c *httpx.Ctx) error {
    source, header, err := c.R.FormFile("file")
    if err != nil {
        return errorsx.New(errorsx.CodeBadRequest, "file required")
    }
    defer source.Close()

    key := "uploads/" + uuid.NewString() + filepath.Ext(header.Filename)
    object, err := h.files.Put(c.R.Context(), key, source, header.Size)
    if err != nil {
        return errorsx.Wrap(err, errorsx.CodeBadRequest, "save file failed")
    }
    publicURL, _ := h.files.PublicURL(object.Key)
    return c.OK(map[string]any{
        "key": object.Key, "size": object.Size, "url": publicURL,
    })
}
```

应使用随机对象 key，不能信任客户端文件名作为存储路径。扩展名仅用于展示，不能代替
内容类型和病毒安全检测。`size=-1` 可用于大小未知的流；本地驱动仍会应用 MaxBytes。

## 读取与删除

```go
body, object, err := files.Get(ctx, key)
if errors.Is(err, storage.ErrNotFound) {
    return errorsx.New(errorsx.CodeNotFound, "file not found")
}
if err != nil {
    return err
}
defer body.Close()
return c.Stream(httpx.StreamOptions{ContentLength: object.Size}, body)
```

Delete 对不存在的对象返回 nil，适合重复清理任务。Put 返回实际写入大小；声明 size
时若与实际内容不一致返回 `ErrSizeMismatch`，超过限制返回 `ErrTooLarge`。

## 对象列表与清理

`storage.Lister` 是可选的列表能力，`storage.Local` 已实现，不影响其他 Store 驱动：

```go
lister := files // *storage.Local 实现 Lister。
page, err := lister.List(ctx, storage.ListOptions{
    Prefix: "avatars/",
    After:  lastKey, // 上一页最后一个 Key。
    Limit:  100,     // 默认 50，最大 1000。
})
```

结果按 Key 字典序返回并包含大小和修改时间，After 用于稳定翻页。Prefix 会经过与对象
key 相同的路径安全校验；Prefix 也可以指向单个文件。`.rapidgo-*` 内部临时文件和符号
链接不会出现在结果中。对象较多时应缩小 Prefix、使用 After 翻页并控制 Limit，不要在
请求线程中递归扫描超大目录。

## 附件下载与 Range

`httpx.Ctx.Download` 接收 `io.ReadSeeker`，基于标准库 `http.ServeContent` 支持 Range
断点下载、HEAD、If-Modified-Since 和自动 Content-Type。Local 返回的 `*os.File` 可直接使用：

```go
body, _, err := files.Get(c.R.Context(), key)
if err != nil {
    return err
}
defer body.Close()
content, ok := body.(io.ReadSeeker)
if !ok {
    return errorsx.New(errorsx.CodeInternal, "download content is not seekable")
}
return c.Download(httpx.DownloadOptions{
    Filename: "report.pdf",
    ModTime:  objectModTime,
}, content)
```

Filename 不能包含路径分隔符、CR/LF 或 NUL，中文等非 ASCII 名称通过标准 filename*
输出。ContentType 可显式指定，留空时按扩展名或内容检测。默认设置 no-store 和 nosniff；
私有下载仍必须先完成鉴权。响应开始后不能再把读取错误替换为 JSON 错误页。其他存储
驱动若只提供 io.Reader，可使用 `c.Stream` 顺序写出，或按业务需求使用临时文件/可寻址缓冲，
不要为支持 Range 而无限制地把大文件读入内存。Stream 会正确标记响应已写出，流中断后
框架只记录错误，不再向部分内容后追加 JSON 错误页。

## 原子性与安全边界

Local 在目标目录创建临时文件，写入、大小校验、权限设置和 Sync 成功后才原子重命名，
并对父目录执行 fsync，降低崩溃后 rename 不可见的风险。
读取失败不会留下半截对象，覆盖写失败不会破坏旧对象。以下 key 会被拒绝：

- 空 key、绝对路径、`.` 或 `..`。
- 包含 `..` 路径穿越、反斜杠、NUL。
- 重复斜杠、末尾斜杠等非规范形式。

Root 及其子目录应只由服务账号管理；本地实现不清理外部用户预先创建的恶意符号链接。
上传目录不应作为可执行目录，公网访问前仍需校验文件类型、配额、访问权限和病毒扫描。
Local 不提供跨设备原子 rename，临时文件与目标始终位于同一目录。

## 私有对象签名 URL

`storage.URLSigner` 可为私有对象签发短期下载地址，无需把对象设为公开：

```go
signer, err := storage.NewURLSigner(os.Getenv("STORAGE_URL_SECRET"))
if err != nil {
    return err
}
downloadURL, err := signer.SignedURL("https://api.example.com/download",
    "reports/user 1.pdf", 10*time.Minute)
```

生成地址包含转义后的对象 key、Unix 过期时间和 HMAC-SHA256 signature。签名密钥应使用
独立高熵密钥并放入环境变量或密钥管理系统，不要与 JWT 密钥复用。

下载接口校验后再读取对象：

```go
func (h *FileHandler) Download(c *httpx.Ctx) error {
    key := c.Param("id") // 示例使用 /download/{id}，复杂路径可按业务解析。
    expires, err := strconv.ParseInt(c.Query("expires"), 10, 64)
    if err != nil {
        return errorsx.New(errorsx.CodeBadRequest, "invalid expiry")
    }
    if err := h.signer.Verify(key, expires, c.Query("signature")); err != nil {
        return errorsx.New(errorsx.CodeForbidden, "invalid or expired download URL")
    }
    body, _, err := h.files.Get(c.R.Context(), key)
    if err != nil {
        return err
    }
    defer body.Close()
    _, err = io.Copy(c.W, body)
    return err
}
```

签名覆盖完整 key 和 expires，修改路径或时间都会失败。Verify 使用常量时间比较，
过期返回 `ErrURLExpired`，签名错误返回 `ErrInvalidURLSignature`。短 TTL 更适合敏感
文件；需要撤销时应使用独立下载权限表或禁用对象 key，不能把长期签名当权限系统。
签名 URL 本身就是临时凭证，不应写入访问日志、分析平台或 Referer 可泄露的位置。

## 本地存储就绪探活

`storage.Local` 实现 `HealthCheck(ctx)`，可直接注册到 readiness：

```go
healthReg.Register("storage", files)
```

探活会在 Root 创建、写入并删除 `.rapidgo-health-*` 临时文件，验证目录存在且可写，
不依赖已有业务文件。根目录不是目录、无写权限、磁盘异常或 Context 取消会返回错误，
避免存储故障时实例仍被判定为可接收上传。临时文件无论成功失败都会清理。
