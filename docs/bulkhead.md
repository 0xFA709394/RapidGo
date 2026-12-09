# Bulkhead 并发隔离

`bulkhead.Limiter` 限制同时执行的任务数和等待队列长度，防止单个慢接口或下游依赖
耗尽 goroutine、连接池和内存。它与限流不同：限流控制单位时间请求数，Bulkhead 控制
同一时刻的并发占用。

## 独立使用

```go
limiter, _ := bulkhead.New(8, 16) // 最多 8 个执行，16 个等待。
err := limiter.Do(ctx, func(ctx context.Context) error {
    return generateReport(ctx, reportID)
})
switch {
case errors.Is(err, bulkhead.ErrFull):
    // 执行及等待名额均满，快速降级或排队到 MQ。
case errors.Is(err, context.DeadlineExceeded):
    // 等待期间调用方超时。
}
```

也可以手动 `Acquire`，但必须 defer 返回的 release；release 幂等，重复调用安全。
Do 会在返回或 panic 时自动释放。maxQueue=0 表示无并发名额时立即返回 ErrFull。

## HTTP Server 接入

```go
reportLimiter, _ := bulkhead.New(4, 8)
api.GET("/reports/{id}/export", handler.ExportReport,
    middleware.Bulkhead(reportLimiter))
```

中间件在执行和等待名额均满时返回 HTTP 503 / CodeUnavailable，不进入业务 Handler；
等待可被请求 Context 取消。建议只保护报表、导出、AI 调用等重资源路由，不要让所有
轻量请求共享一个很小的全局并发池。

## HTTP Client 接入

```go
limiter, _ := bulkhead.New(16, 32)
client, _ := client.New("https://search.example.com", client.Options{
    Timeout:  3 * time.Second,
    Bulkhead: limiter,
    Breaker:  breaker,
})
```

Client 先获取 Bulkhead 名额，再进入熔断和实际请求，结束后自动释放。满员返回可用
`errors.Is(err, bulkhead.ErrFull)` 判断的错误，不会发起网络调用。每个下游服务使用
独立 Limiter，避免一个慢服务阻塞全部依赖。

执行超时、队列长度和 MaxQueue 应配合设置：队列只提供短时间削峰，不是持久队列；
等待时间必须由调用方 Context 限制。不可丢失任务应写入 MQ，而不是无限扩大内存队列。
Bulkhead 与超时、有限重试、Circuit Breaker 组合使用，分别解决资源占用、失败放大和
持续故障隔离。
