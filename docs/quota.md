# 用量配额

`quota` 提供按小时/天/月固定窗口的用量配额，适合 API 调用次数、短信条数、
AI token 等资源上限。与请求速率限流不同：限流控制“每秒/每分钟多快”，配额控制
“每个周期总共多少”。

## 初始化

```go
redisClient := redisx.NewClient(redisx.Options{Addr: os.Getenv("REDIS_ADDR")})
store, err := quota.NewRedisStore(redisClient)
if err != nil {
    return err
}
manager, err := quota.New(store, "api-quota")
if err != nil {
    return err
}

decision, err := manager.Take(ctx, "tenant-A", 1000, quota.PeriodMonth, 1)
if err != nil { ... }
if !decision.Allowed {
    log.Warn("quota exceeded", "used", decision.Used, "reset_at", decision.ResetAt)
}
```

`Take` 原子检查并扣减；超限时不增加用量。`cost` 支持一次扣多个单位（如 token 数）。
`Reset` 可清除当前窗口用量（管理操作）。

## HTTP 中间件

```go
router.GET("/v1/chat", handler.Chat, quota.Middleware(quota.MiddlewareOptions{
    Manager: manager,
    Limit:   1000,
    Period:  quota.PeriodMonth,
    Cost:    1,
    KeyFunc: func(r *http.Request) string {
        return tenant.From(r.Context()) // 或用户 ID
    },
}))
```

- 默认 KeyFunc：认证用户 ID，未认证时使用客户端 IP；
- 超限返回 429 + `errorsx.CodeTooManyRequests`；
- 成功/失败均写 `X-Quota-Limit`、`X-Quota-Used`、`X-Quota-Remaining`、
  `X-Quota-Reset`（RFC3339 UTC）；
- 429 额外写 `Retry-After`（秒）；
- 存储故障默认返回 503；`FailOpen: true` 时放行并依赖监控告警。

## 窗口语义

- `PeriodHour`：UTC 整点；
- `PeriodDay`：UTC 00:00；
- `PeriodMonth`：UTC 每月 1 日 00:00；
- key 中包含窗口起点，跨周期自动使用新 key；
- Redis key TTL 到窗口结束，过期自动清理；
- 不同 key/period 完全隔离。

固定窗口在边界可能出现短时双倍额度（与常见固定窗口限流一致）；需要严格平滑时，
可在业务层叠加滑动窗口/令牌桶，或把窗口边界写入业务规则。

## Store

- `NewMemoryStore`：进程内，单实例/测试；
- `NewRedisStore`：Lua 原子检查+扣减，多实例共享；Redis 故障时按中间件策略处理；
- 自定义 Store 实现 `Take/Reset` 即可接入其他存储。

Redis 需要保证时间/TTL 正常；多实例必须使用同一 Redis 与相同 prefix，否则配额会分裂。

## 生产建议

- 配额 key 带租户/用户/资源维度，避免全局限额误伤；
- 对 429 做客户端退避与配额查询接口；
- 监控 Used/Remaining/拒绝率，提前扩容或调整限额；
- 配额不是计费账单：计费需要独立用量流水、幂等与对账；
- 重要配额变更走审计与灰度，避免一次性放开/收紧；
- 与 `middleware.RateLimit` 组合使用：先限流保护系统，再扣业务配额。
