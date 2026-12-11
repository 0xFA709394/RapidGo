# 安全事件

`middleware.SecurityEvents` 将安全相关的拒绝响应转换为结构化事件，便于审计、告警和
SIEM 接入，而不复制请求体或敏感 Header。

默认监听：

| HTTP 状态 | Reason |
|---|---|
| 401 | `unauthorized` |
| 403 | `forbidden` |
| 413 | `payload_too_large` |
| 429 | `rate_limited` |

## 接入

```go
router.Use(middleware.RequestID(log)) // 先生成 request_id
router.Use(middleware.JWT(cfg.JWT.Secret))
router.Use(middleware.SecurityEvents(func(ctx context.Context, event middleware.SecurityEvent) {
    // 快速返回：写日志、消息队列或审计库；不要阻塞请求。
    securitySink.Send(event)
}))
```

也可直接写结构化 WARN 日志：

```go
router.Use(middleware.SecurityLog(log))
```

事件字段：

- `reason`、`status`
- `user_id`、`tenant_id`（若已通过 JWT/API Key 注入 Principal）
- `method`、路由模式 `path`
- `client_ip`、`request_id`

## 顺序与信任边界

- 放在 `RequestID`、认证中间件之后，才能拿到请求 ID 和用户身份；
- 默认不信任 `X-Forwarded-For`；只有在直接上游会清洗该头时才设置
  `TrustProxy: true`；
- 只记录拒绝事件，不记录 2xx/5xx；5xx 由访问日志、Recovery 和指标处理；
- Sink 应快速返回并自行异步落库/重试，避免拖慢安全拒绝路径；
- 可自定义状态码映射：

```go
middleware.SecurityEventsWithOptions(sink, middleware.SecurityEventOptions{
    Statuses: map[int]string{451: "legal_blocked"},
})
```

## 指标

HTTP 中间件可通过 `SecurityEventOptions.Metrics` 直接计数：

```go
router.Use(middleware.SecurityEventsWithOptions(sink, middleware.SecurityEventOptions{
    Metrics: metrics.New(cfg.App.Name),
}))
```

输出：

```text
app_security_events_total{protocol="http",reason="forbidden"} 3
app_security_events_total{protocol="http",reason="rate_limited"} 1
```

gRPC 使用 `grpcx.WithSecurityMetrics(m)` 或 `NewUnarySecurityEventsWithMetrics`，
标签为 `protocol="grpc"`。指标适合告警曲线，明细事件仍写入 Sink/审计库。

## GORM 存储

`securityevents.GormStore` 可直接作为异步 Sink 的 Store：

```go
store, err := securityevents.NewGormStore(db)
if err != nil { return err }
if err := store.AutoMigrate(); err != nil { return err }

sink, err := securityevents.NewSink(store, securityevents.Options{})
app.Register(sink)
router.Use(middleware.SecurityEvents(sink.Handler()))
```

表名 `rapidgo_security_events`，字段包含 reason/status/user/tenant/method/path/client_ip/
request_id，不保存请求体或敏感 Header。查询示例：

```go
status := 403
records, total, err := store.List(ctx, securityevents.Filter{
    Reason:    "forbidden",
    UserID:    "u1",
    Status:    &status,
    Since:     &start,
    PathPrefix: "GET /admin",
    Limit:     100,
})
```

`List` 按 ID 倒序，`Limit` 默认 100、最大 1000，可按 reason/user/tenant/status/
path 前缀/request_id/时间范围过滤。

时间序列：

```go
points, err := store.Trend(ctx, since, until, time.Minute)
// []TrendPoint{{Start, Count}, ...} 含 0 值桶，最多 10000 个
series, err := store.TrendBy(ctx, "reason", since, until, time.Minute)
// []TrendSeries{{Value:"forbidden", Points:...}, ...}
```

单条查询与聚合：

```go
record, err := store.Get(ctx, id) // 不存在返回 ErrNotFound
counts, err := store.CountByReason(ctx, &since, &until)
// []ReasonCount{{Reason:"forbidden",Count:12}, ...}

byTenant, err := store.CountBy(ctx, "tenant_id", &since, &until)
// 支持 reason/status/tenant_id/client_ip/method
```

导出为 NDJSON（适合事件响应取证/离线分析）：

```go
file, _ := os.Create("security-events.ndjson")
defer file.Close()
count, err := store.ExportNDJSON(ctx, securityevents.Filter{Reason: "forbidden"}, file, 1000)
```

导出按 ID 升序分批，返回导出条数；写入失败返回错误。
`Filter.MaxRecords` 可限制导出条数（0=不限制），适合给人工导出设置上限。

CSV 导出：

```go
count, err := store.ExportCSV(ctx, securityevents.Filter{Status: &status}, file, 1000)
```

CSV 列：id、created_at、reason、user_id、tenant_id、method、path、status、client_ip、
request_id；时间使用 RFC3339Nano。字段以 `= + - @` 或 Tab/CR 开头时会加 `'` 前缀，
防止 Excel/Sheets 公式注入。

导出审计：

```go
store.SetExportObserver(func(format string, filter securityevents.Filter, rows int64, err error) {
    // 记录谁导出了多少条、是否失败；可写入审计/安全事件
})
```

观察者在导出完成（含失败）时同步回调，应快速返回，避免阻塞导出。

内置日志观察者：

```go
store.SetExportObserver(securityevents.LogExportObserver(log))
```

输出格式、条数、过滤条件（reason/user/tenant/request_id/status/max_records）
与错误；不记录导出内容。

组合多个观察者：

```go
store.SetExportObserver(securityevents.MultiExportObserver(
    securityevents.LogExportObserver(log),
    auditObserver, // 自定义：写入审计/安全事件/指标
))
```

`MultiExportObserver` 忽略 nil，按注册顺序同步调用。观察者 panic 会被隔离，
不会中断导出或其他观察者；生产代码仍应避免在观察者中 panic。

可限制观察者同步执行时间：

```go
store.SetExportObserverTimeout(100 * time.Millisecond)
```

超时后导出继续返回；观察者 goroutine 可能仍在运行，观察者必须自行避免永久阻塞。
传入 `Metrics` 后输出 `security_export_observer_timeouts_total`。生产环境应结合保留策略定期清理：

```go
for {
    deleted, err := store.PurgeBefore(ctx, time.Now().Add(-90*24*time.Hour), 1000)
    if err != nil { return err }
    if deleted == 0 { break }
}
```

`PurgeBefore` 按时间分批删除，`limit<=0` 默认 1000、最大 10000，可接入 cron。

需要归档时使用：

```go
archived, err := store.Archive(ctx, objects, "security-events/", cutoff, 1000)
```

每批写 NDJSON + `.sha256` sidecar，全部成功后才删除源记录，语义与审计归档一致。

自动维护：

```go
maintenance, err := securityevents.NewMaintenance(securityevents.MaintenanceOptions{
    Store:     store,
    Target:    objects,
    Retention: 90 * 24 * time.Hour,
    Interval:  24 * time.Hour,
})
app.Register(maintenance)
```

Start 立即归档一次，之后按 Interval 运行；归档失败保留源记录并记录 ERROR。
`Run` 并发调用会串行化，避免重复归档同一批记录。
传入 `Metrics` 后输出 `archive_runs_total{kind="security_events"}`、
`archived_records_total`、`archived_objects_total` 与最后成功时间。
可使用 `securityevents.VerifyArchive` / `VerifyArchives` 或通用
`storage.VerifyChecksum` / `VerifyChecksums` 校验。

## 异步批量写入

安全拒绝路径不应等待数据库/消息队列。`securityevents.Sink` 提供队列 + 批量 + 重试：

```go
sink, err := securityevents.NewSink(store, securityevents.Options{
    QueueSize:     4096,
    BatchSize:     50,
    FlushInterval: time.Second,
    WriteTimeout:  5 * time.Second,
    MaxRetries:    2,
})
if err != nil { return err }
app.Register(sink) // Start/Stop 纳入 App 生命周期

router.Use(middleware.SecurityEvents(sink.Handler()))
```

- 队列满时丢弃并累计 `Dropped()`，不阻塞请求；
- Stop 会停止接收、排空队列并等待批量写入；
- Store 实现 `Write(ctx, []middleware.SecurityEvent) error`；
- 写入失败按 `MaxRetries` 重试，最终失败记录 ERROR 日志。

## gRPC

gRPC 使用 `grpcx.WithSecurityEventSink` / `grpcx.NewUnarySecurityEvents` /
`grpcx.NewStreamSecurityEvents` 记录 `Unauthenticated`、`PermissionDenied` 和
`ResourceExhausted`；字段包含 method、code、user/tenant、peer 与 `x-request-id`。
详见 [gRPC 服务加固](grpc-server.md#安全事件)。

## 与 audit 的区别

`middleware.Audit` 记录写操作（POST/PUT/PATCH/DELETE）的业务审计；`SecurityEvents`
关注认证/授权/限流/体积等安全拒绝，适合单独配置告警规则和保留周期。
