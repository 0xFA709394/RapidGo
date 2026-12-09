# HTTP 幂等与防重复提交

`middleware.Idempotency` 处理创建订单、支付、退款等写接口的客户端重试和重复点击。
客户端在请求头携带唯一 `Idempotency-Key`，首个请求完成后，后续相同请求直接重放
原状态码、响应头和响应体，重放响应带 `Idempotency-Replayed: true`。

## 单实例接入

```go
store := idempotency.NewMemoryStore()

api.POST("/orders", handler.CreateOrder,
    middleware.JWT(cfg.JWT.Secret),
    middleware.Idempotency(store, middleware.IdempotencyOptions{
        Required:  true,
        TTL:       24 * time.Hour,
        LockTTL:   2 * time.Minute,
    }),
)
```

应在 JWT 之后挂载，使不同用户的相同幂等键互不影响。默认 `Required=false`，未携带
幂等键的请求直接通过；生产写接口建议设为 `true`。

## 多实例 Redis 接入

```go
redisClient, _ := cache.Open(cfg.Redis, log)
store, _ := idempotency.NewRedisStore(redisClient.Raw())

app.Register(redisClient)
api.POST("/payments", handler.CreatePayment,
    middleware.JWT(cfg.JWT.Secret),
    middleware.Idempotency(store, middleware.IdempotencyOptions{Required: true}),
)
```

`MemoryStore` 只在当前进程内有效；负载均衡后的多实例服务必须使用 `RedisStore`。
Redis 通过 `SET NX` 和 Lua 脚本原子领取及保存结果，处理令牌可防止过期请求覆盖
新请求的结果。存储不可用或发生冲突时中间件默认拒绝请求，不在失去保护的情况下
继续执行写操作。

## 请求匹配规则

存储键由用户 ID、HTTP 方法、路径和 `Idempotency-Key` 共同计算；请求体与查询参数
另外生成指纹：

- 相同键、相同用户、相同请求：等待正在执行的首个请求，或直接重放已完成响应。
- 相同键但请求体或查询参数不同：返回 HTTP 409 / 业务码 40900。
- 不同用户或不同路由使用相同键：互不影响。
- 首个响应为 5xx：不保存响应并立即释放锁，客户端可以重试。
- 首个响应为 2xx 或 4xx：在 `TTL` 内重放。

`LockTTL` 是单次执行的租约时间，应大于正常处理耗时；`WaitInterval` 控制并发请求
检查完成结果的间隔。请求上下文取消后，等待方立即停止等待。

## 一致性边界

该中间件解决日常重复提交，但不等价于业务上的“恰好一次”。如果进程在业务提交后、
响应保存前崩溃，租约到期后的重试仍可能再次进入业务代码。资金、库存等强一致场景
仍应使用数据库唯一约束、业务流水号和事务作为最终防线。

中间件会缓冲最多 8 MiB 请求体和完整响应，适用于普通 JSON/表单 API，不适用于
WebSocket、SSE、文件流或其他流式响应。

## gRPC unary 幂等

`grpcx.NewUnaryIdempotency` 将相同机制扩展到 unary 写方法，按 Principal、完整方法名和
metadata `idempotency-key` 合并并发调用，成功时缓存 protobuf 响应：

```go
store, _ := idempotency.NewRedisStore(redisClient.Raw())
interceptor, _ := grpcx.NewUnaryIdempotency(store, grpcx.UnaryIdempotencyOptions{
    Namespace: "order-service",
    Required:  true,
    NewResponse: func() proto.Message {
        return &orderpb.CreateOrderReply{}
    },
})
grpcServer := grpcx.NewServer(cfg.GRPC, log,
    grpcx.WithUnaryInterceptor(grpcx.NewUnaryJWT(cfg.JWT.Secret)),
    grpcx.WithUnaryInterceptor(interceptor),
)
```

`NewResponse` 必须返回业务响应的新实例，用于重放时反序列化，不能复用请求类型。
Namespace 用于隔离不同逻辑服务。Required=false 时未带 key 的请求直接执行，生产写方法
建议 true。

并发的同一请求只执行一次，其他调用等待并重放响应。相同 key 但请求 protobuf 内容不同
返回 AlreadyExists；存储故障返回 Unavailable；租约过期返回 Aborted；handler 错误释放
锁，允许重试。不同 Principal 的相同 key 互不影响。

当前实现只缓存成功响应 Body，不缓存 Header/Trailer，也不支持 stream；业务不应依赖
这些元数据作为重放结果。进程在业务提交后、Complete 前崩溃仍可能重试，资金、库存等
强一致操作仍需数据库唯一约束和事务型 Inbox。
