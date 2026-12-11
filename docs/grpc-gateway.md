# HTTP → gRPC JSON Gateway

`grpcx.Gateway` 把 HTTP/JSON 请求转成 gRPC unary 调用，适合同时提供 gRPC 与
REST/JSON 接口、又不想引入完整网关代码生成的场景。它使用 `protojson` 编解码，
并通过 `protoregistry` 解析已注册的 proto 描述符。

## 初始化

```go
conn, err := grpc.NewClient("dns:///user-service:9090",
    grpc.WithTransportCredentials(insecure.NewCredentials()))
if err != nil {
    return err
}

gateway, err := grpcx.NewGateway(conn,
    grpcx.WithGatewayForwardHeaders("Authorization", "X-Request-Id", "traceparent"),
    grpcx.WithGatewayEnvelope(false), // true 时包成 {"code":0,"msg":"ok","data":...}
    grpcx.WithGatewayMaxBodyBytes(4<<20),
)
if err != nil {
    return err
}

if err := gateway.Handle(http.MethodGet, "/v1/users/{id}", "user.v1.UserService/GetUser"); err != nil {
    return err
}
if err := gateway.Handle(http.MethodPost, "/v1/users", "user.v1.UserService/CreateUser"); err != nil {
    return err
}

router := httpx.NewRouter()
if err := gateway.Register(router); err != nil {
    return err
}
```

- gRPC 方法名支持 `pkg.Service/Method` 或 `pkg.Service.Method`；
- 服务/消息描述符必须已通过生成的 `*.pb.go` 注册到 `protoregistry.GlobalFiles`；
- 仅支持 unary 方法，流式方法在注册时直接报错；
- 路由是显式的，不依赖 `google.api.http` 注解。

## 参数绑定

- 请求体：`protojson.Unmarshal` 到动态消息，字段名支持 proto JSON 名/camelCase；
- 路径参数：`{field}` 绑定到顶层字段，支持 string/bool/整数/浮点/枚举/bytes/嵌套消息；
- 查询参数：同名顶层字段；重复参数绑定 repeated 字段；
- 路径参数覆盖请求体中的同名字段；
- `bytes` 查询参数按原始字节处理，嵌套消息参数按 JSON 解析。

```bash
curl 'http://localhost:8080/v1/users/42?fields=name'
curl -X POST http://localhost:8080/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"name":"alice"}'
```

响应为 protojson；`EmitUnpopulated` 开启，零值字段也会输出。开启 Envelope 后：

```json
{"code":0,"msg":"ok","data":{"id":"42","name":"alice"}}
```

## Header / Metadata

默认转发 `authorization`、`x-request-id`、`traceparent`、`tracestate`、`baggage`。
可通过 `WithGatewayForwardHeaders` 自定义白名单；未列出的 Header 不会进入 gRPC
metadata。网关不会自动认证，仍需在 HTTP 路由/全局中间件完成 JWT/签名/权限校验。

## 错误映射

gRPC status code 映射为 `errorsx` 业务码：

| gRPC | HTTP / code |
|---|---|
| InvalidArgument, OutOfRange | 400 / 40001 |
| Unauthenticated | 401 / 40100 |
| PermissionDenied | 403 / 40300 |
| NotFound, Unimplemented | 404 / 40400 |
| AlreadyExists, Aborted | 409 / 40900 |
| ResourceExhausted | 429 / 42900 |
| DeadlineExceeded | 504 / 50500 |
| Unavailable | 503 / 50400 |
| 其他 | 500 / 50000 |

gRPC status message 会作为业务提示返回；不要在其中放敏感信息。

## 边界与安全

- 网关只做协议转换，不替代鉴权、限流、参数业务校验与审计；
- 请求体有上限（默认 4 MiB），大文件/流式场景不要走 Gateway；
- 明确配置 Header 白名单，避免把 Cookie/内部 Header 透传给 gRPC 服务；
- 生产使用 TLS/mTLS 连接后端 gRPC，并设置连接超时/重试策略；
- 需要完整 google.api.http 注解、流式转发、OpenAPI 生成时，使用 grpc-gateway 等专用方案。
