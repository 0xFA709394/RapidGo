# OpenAPI 文档

`openapi` 包从 `httpx.Router` 已注册的路由生成 OpenAPI 3.0 规范，并提供
Swagger UI 页面。它不依赖代码生成器或注释解析：接口描述以 Go 结构体、
类型反射和 `httpx.Router.Routes()` 为基础，启动时生成一次并缓存。

## 快速开始

在全部路由注册完成后挂载文档端点：

```go
import "github.com/rapidgo/rapidgo/openapi"

b := openapi.New(openapi.Config{
    Title:       "Order Service",
    Version:     "1.0.0",
    Description: "订单与用户接口",
})

// 标注一条路由（可选；不标注时可通过 IncludeUndocumented 自动收录）
b.Operation(http.MethodGet, "/api/v1/users/{id}", openapi.Operation{
    Summary: "查询用户",
    Tags:    []string{"users"},
    Responses: map[string]openapi.Response{
        "200": openapi.ResponseJSON("OK", b.Schema(model.User{})),
        "404": openapi.ResponseError("用户不存在"),
    },
})

if err := b.Mount(r); err != nil { // GET /openapi.json + GET /docs
    log.Fatal(err)
}
```

- `GET /openapi.json`：规范 JSON（首次请求构建，随后直接返回缓存）。
- `GET /docs`：Swagger UI 页面，可直接发起 Try it out 请求。
- 文档端点自身不会出现在规范中；重复挂载同一路径会返回错误，避免
  `http.ServeMux` 重复注册 panic。

## 路由收录规则

`Build` 遍历 `Router.Routes()`，按「方法 + 路径模式」匹配标注：

| 情况 | 结果 |
|---|---|
| 已标注 | 写入文档，自动补齐 operationId、tag、路径参数与响应 |
| 未标注 + `IncludeUndocumented=false`（默认） | 跳过 |
| 未标注 + `IncludeUndocumented=true` | 自动收录，带最小可用描述 |
| `Operation.Hidden=true` | 跳过（内部接口） |

路径参数（`/users/{id}`）无需重复声明：未显式声明时会自动追加必填字符串参数；
显式声明可指定描述与类型。`{path...}` 通配参数同样会被识别。

自动生成规则：

- **operationId**：`getUsersById` 形式，忽略 `api` 与 `v1` 等版本段；
- **tag**：取路径中第一个非 `api`、非版本号的静态段；
- **responses**：未声明时默认 `200 OK`；
- **组件名**：Go 类型名；不同包同名类型自动加包名前缀或序号，避免冲突。

## 从 Go 类型生成 Schema

`b.Schema(v)` 反射类型并返回 `$ref`（命名结构体）或内联 Schema；所有被引用的
结构体会写入 `components.schemas`，支持递归类型与匿名/内嵌结构体。

```go
type Address struct {
    City string `json:"city" validate:"required"`
}

type User struct {
    ID        uuid.UUID  `json:"id" validate:"required"`
    Name      string     `json:"name" validate:"required,min=2,max=32" doc:"用户名称"`
    Email     string     `json:"email" validate:"omitempty,email"`
    Role      string     `json:"role" validate:"required,oneof=admin user"`
    Age       *int       `json:"age,omitempty" validate:"gte=0,lte=150"`
    Address   *Address   `json:"address,omitempty"`
    Tags      []string   `json:"tags,omitempty" validate:"max=10"`
    Meta      map[string]string `json:"meta,omitempty"`
    CreatedAt time.Time  `json:"created_at"`
    Avatar    []byte     `json:"avatar,omitempty"`
}
```

识别的标签：

| 标签 | 作用 |
|---|---|
| `json` | 字段名、`-` 忽略、`omitempty` |
| `validate` | `required`、`min/max`、`gte/lte`、`len`、`oneof`、`email`、`url`、`uuid`、`datetime`、`date`、`ipv4/ipv6` |
| `doc` / `description` | 字段描述 |
| `format` | 覆盖 OpenAPI format |
| `example` / `default` | 示例值与默认值（按 Schema 类型解析） |
| `deprecated:"true"` | 标记废弃 |

类型映射：`time.Time` → `string/date-time`，`time.Duration` → `integer/int64`，
`uuid.UUID` → `string/uuid`，`url.URL` → `string/uri`，`[]byte` → `string/byte`，
`json.RawMessage`/`any` → 任意值，`map[string]T` → 带 `additionalProperties` 的对象。
指针字段在其 Schema 非 `$ref` 时标记 `nullable`。

需要固定组件名或复用公共模型时，可显式注册：

```go
b.Registry().Register("User", model.User{})
// 之后直接使用 openapi.Ref("User")
```

## 安全方案

```go
b := openapi.New(openapi.Config{
    // 全局默认要求 Bearer；Operation.Security 可覆盖
    Security: []openapi.SecurityRequirement{{"bearerAuth": nil}},
})
b.SecurityScheme("bearerAuth", openapi.BearerAuth("登录后获得 JWT"))
b.SecurityScheme("apiKey", openapi.APIKeyAuth("X-API-Key", "服务间调用"))
```

## 自定义挂载路径与离线 UI

```go
if err := b.MountAt(r, "/api/openapi.json", "/api/docs"); err != nil { ... }

// Swagger UI 默认从 unpkg CDN 加载，内网部署可指向本地静态资源
r.HandleRaw(http.MethodGet, "/api/docs", b.DocsHandler(openapi.DocsOptions{
    Title:         "Order Service",
    SpecURL:       "/api/openapi.json",
    SwaggerJSURL:  "/assets/swagger-ui-bundle.js",
    SwaggerCSSURL: "/assets/swagger-ui.css",
}))
```

## 组合建议

- 生产环境可给 `/docs` 加 JWT 或内网访问限制；规范 JSON 是否需要公开按场景决定。
- `IncludeUndocumented=true` 适合快速查看全部路由；对外交付建议逐条标注，
  为请求/响应补齐 `b.Schema(...)`，避免文档与契约脱节。
- 生成的文档是 OpenAPI 3.0.3 JSON，可直接导入 Apifox、Postman、Swagger Editor
  或用于客户端 SDK 生成。
- 规范在首次请求时构建并缓存；请在所有路由注册完成后再发起第一次文档请求，
  或在路由注册完成后立即调用 `Build` 预热。
