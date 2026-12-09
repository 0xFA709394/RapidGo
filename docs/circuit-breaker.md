# 下游熔断器

`circuitbreaker.Breaker` 在依赖持续故障时快速拒绝调用，避免线程、连接和重试继续
压向下游。它是线程安全的三态状态机，可直接用于 HTTP Client，也可包装其他依赖。

## 状态与策略

- **Closed**：正常调用，连续失败达到 FailureThreshold 后打开；成功会清零连续失败。
- **Open**：在 OpenTimeout 内直接返回 `ErrOpen`，不调用下游。
- **HalfOpen**：超时后允许最多 HalfOpenMax 个并发探测；连续成功达到
  SuccessThreshold 后恢复 Closed，任一探测失败立即重新 Open。

默认配置：5 次失败、打开 30 秒、2 次成功恢复、半开 1 个并发探测。

## 独立使用

```go
breaker, _ := circuitbreaker.New(circuitbreaker.Options{
    FailureThreshold: 5,
    SuccessThreshold: 2,
    OpenTimeout:      30 * time.Second,
    HalfOpenMax:      1,
})

permit, err := breaker.Acquire()
if errors.Is(err, circuitbreaker.ErrOpen) {
    return errorsx.New(errorsx.CodeUnavailable, "dependency unavailable")
}
if err != nil {
    return err
}

err = callDependency(ctx)
if ctx.Err() != nil {
    permit.Discard() // 调用方取消不计入下游健康，但释放半开名额。
    return ctx.Err()
}
permit.Record(err == nil)
return err
```

每个 Permit 必须且只能 Record 或 Discard 一次。凭证带状态代际，打开前已放行、状态
迁移后才返回的旧请求不会错误修改新状态。重复完成会被忽略。

## HTTP Client 集成

```go
breaker, _ := circuitbreaker.New(circuitbreaker.Options{
    FailureThreshold: 5,
    OpenTimeout:      10 * time.Second,
})
client, _ := client.New("https://orders.example.com", client.Options{
    Timeout:      3 * time.Second,
    MaxAttempts:  3,
    Breaker:      breaker,
})
```

HTTP Client 将网络错误、429 和 5xx 计为失败；普通 4xx 属于下游正常响应，不计故障。
Context 取消通过 Discard 释放凭证。熔断统计覆盖一次完整 Do（包括内部重试），不是每个
重试 attempt 都单独改变状态。Breaker 打开时直接返回可 `errors.Is(err,
circuitbreaker.ErrOpen)` 的错误，不再发起网络请求。

建议为每个独立下游服务使用独立 Breaker，不要在所有服务之间共享状态。熔断阈值、
超时和重试应配合设置：较长 OpenTimeout 给依赖恢复时间，半开少量探测避免恢复瞬间
再次被打垮。熔断不能替代超时、有限重试、舱壁并发限制和业务降级。
