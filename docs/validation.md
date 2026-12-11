# 结构体校验（内置 validator）

`validator` 是框架内置的标签校验器，已替代 `go-playground/validator`，供
`httpx.Bind/BindQuery` 与业务代码使用。

## 使用

```go
type CreateUser struct {
    Name  string `json:"name" validate:"required,min=2,max=32"`
    Email string `json:"email" validate:"omitempty,email"`
    Age   int    `json:"age" validate:"gte=0,lte=150"`
    Role  string `json:"role" validate:"required,oneof=admin user guest"`
}

var req CreateUser
if err := c.Bind(&req); err != nil {
    return err
}
```

校验失败统一返回 `CodeValidation`，`Bind` 会自动处理，不需要手动调用 validator。

## 支持规则

| 规则 | 说明 |
|---|---|
| `required` | 非零值；字符串非空、切片/Map 非空、指针非 nil |
| `omitempty` | 零值时跳过后续规则 |
| `min` / `max` / `len` | 数字比较数值；字符串/切片/Map 比较长度 |
| `eq` / `ne` / `gt` / `gte` / `lt` / `lte` | 数值比较；字符串按长度比较 |
| `oneof` | 空格分隔的枚举值 |
| `email` / `url` | 邮箱/绝对 URL |
| `uuid` / `ip` / `ipv4` / `ipv6` | 格式校验 |
| `alpha` / `alphanum` / `numeric` | 字符类型 |
| `contains` / `startswith` / `endswith` | 字符串包含/前后缀 |
| `dive` | 对切片/数组/Map 元素继续应用后续规则 |
| `-` | 跳过字段 |
| 自定义 tag | `RegisterValidation(tag, fn)` |

嵌套结构体会递归校验（`time.Time` 除外）；未识别的 tag 会作为校验失败。

## 自定义规则

```go
if err := httpx.RegisterValidation("business_code", func(fl validator.FieldLevel) bool {
    return strings.HasPrefix(fl.Field().String(), "RG-") && fl.Param() == ""
}); err != nil {
    panic(err)
}

type Request struct {
    Code string `json:"code" validate:"required,business_code"`
}
```

- `FieldLevel` 提供 `Field/Param/FieldName/Parent/Top`；
- tag 或函数为空、重复注册会返回错误；
- 规则函数必须并发安全且快速返回，不要做网络/数据库 IO；
- 复杂跨字段/跨服务校验放在 Service 层。

## 与 go-playground/validator 的差异

- 当前实现覆盖框架常用规则，未实现 `required_if`、`excluded_*`、`dive` 的 key/endkeys、
  `structonly`、translations、别名等高级特性；
- 不再依赖 `go-playground/validator/v10`、locales、universal-translator；
- 如迁移现有项目使用了未支持规则，请先在本地补充规则或改用显式业务校验。
