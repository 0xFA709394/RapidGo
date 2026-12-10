# gRPC Client

`grpcx.NewClient` 提供内部服务 gRPC 调用所需的传输安全、认证 metadata、OTel 和
按方法声明的幂等重试。返回标准 `*grpc.ClientConn`，可直接生成 protobuf Client。

## TLS 与开发模式

```go
credentials := credentials.NewTLS(&tls.Config{
    ServerName: "order.internal.example.com",
    MinVersion: tls.VersionTLS12,
})
conn, err := grpcx.NewClient("order.internal.example.com:443", grpcx.ClientOptions{
    Credentials: credentials,
    BearerToken: serviceJWT,
    APIKey:      serviceAPIKey,
})
if err != nil {
    return err
}
defer conn.Close()

client := orderpb.NewOrderServiceClient(conn)
```

必须显式提供 Credentials 或设置 `Insecure=true`，两者互斥。Insecure 仅用于本地开发
和 bufconn 测试，生产环境不要依赖隐式明文默认值。BearerToken 写入 authorization，
APIKey 写入 x-api-key，同时覆盖 unary 和 stream 调用。

`grpc.NewClient` 不阻塞建立连接，首次 RPC 才会触发实际建连。ClientConn 应长期复用并由
调用方关闭；额外 `DialOptions` 可接入自定义 resolver、负载均衡或 bufconn。

## 客户端 unary 总超时

ClientOptions.UnaryTimeout 为一次 unary RPC 设置包含全部重试的总超时：

```go
conn, err := grpcx.NewClient(target, grpcx.ClientOptions{
    Credentials: credentials,
    UnaryTimeout: 5 * time.Second,
})
```

超时拦截器位于重试拦截器外层，每次重试不会重新获得完整超时窗口。调用方 Context
已有更早截止时间时仍优先生效。零值保持原行为，负数配置会被拒绝；stream 不使用该配置。

## 服务端 TLS

gRPC Server 可通过配置启用证书加密，最低 TLS 版本为 1.2：

```yaml
grpc:
  enabled: true
  addr: ":9090"
  tls:
    cert_file: "/path/to/server-cert.pem"
    key_file: "/path/to/server-key.pem"
    client_ca_file: "/path/to/client-ca.pem" # 可选：校验客户端证书
    require_client_cert: true                # 可选：强制 mTLS
```

cert_file 与 key_file 必须同时配置，证书加载失败会在监听端口前拒绝启动。两项均留空时
保持明文监听，仅建议本地开发或受控测试使用。生产客户端应配置正确的 RootCAs 和
ServerName，证书必须覆盖实际访问的 DNS 名或 IP；不要用 InsecureSkipVerify 代替 CA 校验。

只配置 client_ca_file 时，客户端提供证书就必须通过该 CA 验证；同时开启
require_client_cert 后，未提供有效客户端证书的握手会被拒绝。客户端证书应具有 Client
Auth 扩展用途，CA 文件包含无效内容时同样启动失败。mTLS 提供双向身份认证，静态 Token、
JWT、API Key 和全部 unary/stream 拦截器仍可继续复用，用于应用层身份与细粒度授权。

## 服务端 unary 超时

可为全部业务 unary RPC 设置服务端执行窗口：

```yaml
grpc:
  unary_timeout: 10s
```

超时后处理器 Context 返回 DeadlineExceeded，并由默认 ErrorMapper 映射为对应 gRPC 状态。
health 探针不受限制，零值保持原行为，负数配置会被拒绝。业务处理器仍需监听 Context，
Go 无法强杀忽略取消的函数。stream 不使用该配置，长流应由业务按协议设置独立生命周期。

## 按方法幂等重试

```go
conn, err := grpcx.NewClient(target, grpcx.ClientOptions{
    Credentials: credentials,
    Retry: grpcx.ClientRetryOptions{
        MaxAttempts:     3,
        InitialBackoff:  100 * time.Millisecond,
        MaxBackoff:      time.Second,
        IdempotentMethods: map[string]bool{
            "/order.v1.OrderService/GetOrder": true,
            "/order.v1.OrderService/ListOrders": true,
        },
        RetryCodes: []codes.Code{codes.Unavailable, codes.ResourceExhausted},
    },
})
```

默认最多 3 次、退避 100ms 至 1s，重试码为 Unavailable 和 ResourceExhausted。
未在 IdempotentMethods 中声明的方法不会重试，即使返回 Unavailable。只有确认可安全
重复执行全部方法后才使用 RetryAllMethods；DeadlineExceeded 默认不重试，因为下游可能
已经完成处理。

`MaxAttempts=1` 禁用重试。退避期间 Context 取消会立即停止。自动重试只覆盖 unary，
stream 不自动重建，避免重复流式消息；可通过 StreamInterceptors 实现业务特定策略。

## 错误处理与 OTel

RPC 错误继续使用标准 `status.Code(err)` 和 `status.Convert(err)`，不要把所有错误都映射
为 Internal。Server 默认接入 unary/stream ErrorMapper，errorsx 业务码会转换为对应 gRPC
状态，Context 取消和超时映射为 Canceled/DeadlineExceeded，已有 status 错误原样保留。
访问日志和指标记录映射后的最终状态。Client 默认注册 `otelgrpc.NewClientHandler`，与
服务端 OTel 一起形成调用链。
UnaryInterceptors、StreamInterceptors 可追加日志、自定义指标或业务 metadata。

创建订单、支付等写 RPC 如果需要重试，应先让服务端支持请求唯一 ID 和业务幂等，再将
对应方法显式加入 IdempotentMethods；仅凭方法名称 GET/POST 风格无法推断 gRPC 是否安全。
