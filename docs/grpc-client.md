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
为 Internal。Client 默认注册 `otelgrpc.NewClientHandler`，与服务端 OTel 一起形成调用链。
UnaryInterceptors、StreamInterceptors 可追加日志、自定义指标或业务 metadata。

创建订单、支付等写 RPC 如果需要重试，应先让服务端支持请求唯一 ID 和业务幂等，再将
对应方法显式加入 IdempotentMethods；仅凭方法名称 GET/POST 风格无法推断 gRPC 是否安全。
