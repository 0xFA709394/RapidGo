# 请求绑定与表单

`httpx.Ctx.Bind` 现在统一支持 JSON、`application/x-www-form-urlencoded` 和
`multipart/form-data`，绑定后都执行 `validate` 标签校验。

## JSON

```go
type CreateUserRequest struct {
    Name  string   `json:"name" validate:"required"`
    Email string   `json:"email" validate:"required,email"`
    Tags  []string `json:"tags"`
}
if err := c.Bind(&req); err != nil {
    return err
}
```

JSON 使用 `json` 标签；空 Body 仅执行校验。非法 JSON 和非法 Content-Type 返回
CodeBadRequest，字段校验失败返回 CodeValidation。未显式设置 Content-Type 时保持
JSON 兼容行为，客户端仍应正确声明 application/json。

需要拒绝客户端字段拼写错误或缩小单路由 Body 上限时使用 BindWithOptions：

```go
err := c.BindWithOptions(&req, httpx.BindOptions{
    DisallowUnknownFields: true,
    MaxBodyBytes: 64 << 10, // 64 KiB；<=0 使用默认 8 MiB。
})
```

DisallowUnknownFields 同时检查顶层和嵌套 JSON 对象，多个连续 JSON 值也会返回
CodeBadRequest。默认 Bind 保持原有未知字段兼容行为；表单不支持该 JSON 专用选项，
但 MaxBodyBytes 同样适用于 URL-encoded 和 multipart 请求。

请求体超过 `MaxBodyBytes` 返回 `CodePayloadTooLarge`（HTTP 413、gRPC
ResourceExhausted），不再误报为普通参数错误。

对不经过 `Bind` 的原始 Body 处理，可使用全局中间件或服务器配置：

```go
r.Use(middleware.BodyLimit(8 << 20)) // 8 MiB，<=0 不限制
```

`Content-Length` 超限会立即返回 413；分块传输由 `http.MaxBytesReader` 在读取时
限制，读取方（如 `Bind`）负责转换为 413。也可通过 `http.max_body_bytes` 在服务器级
统一启用。上传路由应按文件上限配置更大的值或在服务器级设为 0。

## URL-encoded 与 multipart 表单

```go
type ProfileForm struct {
    Name    string        `form:"name" validate:"required"`
    Age     int           `form:"age" validate:"gte=18"`
    Active  bool          `form:"active"`
    Tags    []string      `form:"tags"`
    Timeout time.Duration `form:"timeout"`
}
if err := c.Bind(&req); err != nil {
    return err
}
```

表单使用 `form` 标签，缺省为字段名小写，支持 string、bool、int/int64、float32/64、
time.Duration 和 []string。字符串切片同时接受：

```text
tags=a,b&tags=c
```

最终得到 `[]string{"a", "b", "c"}`。URL-encoded 只绑定 Body 表单值，不与 Query 混用；
Query 仍使用 `c.BindQuery`，两者共享转换和 validate 逻辑。

multipart 表单解析后也可继续调用 `c.FormFile` 或 `c.SaveUpload` 读取文件字段：

```go
if err := c.Bind(&req); err != nil {
    return err
}
file, header, err := c.FormFile("avatar")
```

Bind 对 JSON 和表单请求统一应用 8 MiB Body 上限；大文件上传应优先使用 SaveUpload
的独立大小限制，或 storage.Store 流式写入，避免把文件内容加载进内存。

## 上传类型与大小白名单

需要限制图片、PDF 等类型时使用 `SaveUploadWithOptions`：

```go
result, err := c.SaveUploadWithOptions("avatar", "./data/uploads", httpx.UploadOptions{
    MaxBytes:          5 << 20,
    AllowedTypes:      []string{"image/jpeg", "image/png"},
    AllowedExtensions: []string{".jpg", ".jpeg", ".png"},
})
if err != nil {
    return err
}
return c.OK(result)
```

实现读取前 512 字节通过 http.DetectContentType 检查真实 MIME，同时校验扩展名，
并限制实际写入大小，而不是只信任 multipart 声明。SavedName 使用随机 UUID 和小写安全
扩展名，结果包含 OriginalName、Size、ContentType。写失败或超限会删除目标文件，避免
半截文件和磁盘残留。

原 `SaveUpload` 保持兼容，默认不限制 MIME/扩展名。白名单只是基础防线，无法识别所有
伪造内容或恶意文件；公网上传仍需解码验证、病毒扫描、内容安全审核、独立域名和禁止
脚本执行。大图或视频应使用 storage.Store 流式上传并设置用户配额。

## 自定义业务校验规则

`httpx.RegisterValidation` 可注册项目级 validator，Bind/BindQuery 自动复用：

```go
func init() {
    err := httpx.RegisterValidation("business_code", func(fl validator.FieldLevel) bool {
        return strings.HasPrefix(fl.Field().String(), "RG-")
    })
    if err != nil {
        panic(err)
    }
}

type OrderRequest struct {
    Code string `json:"code" validate:"required,business_code"`
}
```

tag 或 fn 为空会返回错误，重复注册同一标签也会失败，避免启动时无意覆盖既有规则。
应在应用启动、接收请求前完成注册，不要在请求 Handler 中动态修改全局 validator。
校验失败继续使用统一 CodeValidation 响应；复杂跨字段规则可在 Service 层补充，不必
把所有业务逻辑塞进标签函数。
