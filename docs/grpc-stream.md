# gRPC Stream 认证与保护

`grpcx` 现在为 unary 和 stream 提供对应的 recovery、访问日志、静态 Token、JWT/撤销、
API Key 和 RBAC，避免只保护 unary 而流式接口缺少认证。

## 装配 JWT 与方法权限

```go
grpcServer := grpcx.NewServer(cfg.GRPC, log,
    grpcx.WithStreamInterceptor(grpcx.NewStreamJWTWithRevoker(cfg.JWT.Secret, revoker)),
    grpcx.WithStreamInterceptor(grpcx.NewStreamMethodRequire(map[string]auth.Requirement{
        "/order.v1.OrderService/StreamOrders": {
            Permissions: []string{"order:read"},
        },
    })),
)
```

`WithStreamInterceptor` 可追加多个拦截器，顺序与 Unary 一致。默认链先执行
NewStreamRecovery、NewStreamAccessLog，再执行业务拦截器。`cfg.GRPC.AuthToken` 配置的
静态 Token 同时应用到 unary 和 stream，无需重复配置。

可用拦截器：

- NewStreamRecovery / NewStreamAccessLog / NewStreamMetrics / NewStreamRateLimit
- NewStreamAuth（静态 Bearer Token）
- NewStreamJWT / NewStreamJWTWithRevoker
- NewStreamAPIKey
- NewStreamRequire / NewStreamMethodRequire

health Check/Watch 按框架约定放行。自定义业务方法应使用完整名称
`/package.Service/Method` 配置权限。

## 建立频率限制

```go
grpcx.WithStreamInterceptor(grpcx.NewStreamRateLimit(rate.Limit(10), 20))
```

NewStreamRateLimit 与 NewUnaryRateLimit 使用共享令牌桶，超限返回 ResourceExhausted，
health 自动放行。Stream 限流只限制**建立频率**，不限制流内每条消息；消息级限流应在
业务协议中按用户、租户或序列号实现。

## 在流处理器中读取身份

认证成功后 Principal 通过包装后的 `stream.Context()` 传递：

```go
func (s *OrderService) StreamOrders(req *orderpb.Request, stream orderpb.OrderService_StreamOrdersServer) error {
    principal, ok := auth.PrincipalFrom(stream.Context())
    if !ok {
        return status.Error(codes.Unauthenticated, "unauthorized")
    }
    return streamOrdersForUser(stream, principal.UserID)
}
```

包装流保留原 ServerStream 的 SendMsg/RecvMsg、SendHeader、SetTrailer 等能力，仅替换
Context，因此 protobuf 生成的服务端代码可以直接使用。

## 长连接边界

认证、撤销检查和 RBAC 在**建立 stream 时**执行，不是每条消息执行一次。长连接期间
撤销 JWT 或修改权限不会自动中断已建立的流；高安全场景应在关键消息/批次中重新
检查，或实现用户会话版本和主动断连机制。

客户端的 Bearer/API Key metadata 已由 `grpcx.NewClient` 同时覆盖 unary 和 stream。
Stream 不做自动重试，重连后应重新进行权限检查并按业务位点恢复，避免重复消息。
