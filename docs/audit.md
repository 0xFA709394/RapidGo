# 业务与安全审计

`middleware.Audit` 记录谁在什么路由执行了什么操作、响应状态、耗时、来源 IP 和请求 ID。
默认只覆盖 POST、PUT、PATCH、DELETE，避免与普通 Access Log 重复记录所有读取。

## 结构化日志接入

```go
admin := api.Group("/admin")
admin.POST("/users", handler.CreateUser,
    middleware.JWT(cfg.JWT.Secret),
    middleware.AuditLog(log),
    middleware.RequirePermissions("user:write"),
)
```

中间件顺序应为：认证（JWT/API Key）→ Audit → 权限检查 → Handler。这样既能记录
Principal，也能记录权限拒绝的 403。全局 Recovery 放在更外层时，Audit 会记录 panic
对应的 500，然后重新抛出交由 Recovery 处理。

审计事件字段：

- `time`：UTC 开始时间。
- `user_id`、`roles`：统一 Principal，匿名时为空。
- `method`、`path`：优先使用低基数路由模板，未匹配时使用 URL Path。
- `status`：HTTP 状态码。
- `duration_ms`：处理耗时。
- `client_ip`、`request_id`：来源和链路关联。

默认不写请求体、响应体、Authorization 或查询参数，避免密码、Token、身份证等敏感
信息进入审计系统。需要业务字段时应在 Handler 内显式生成经过脱敏的领域事件。

## 自定义数据库 Sink

```go
sink := func(ctx context.Context, entry middleware.AuditEntry) {
    record := AuditRecord{
        UserID: entry.UserID, Method: entry.Method, Path: entry.Path,
        Status: entry.Status, RequestID: entry.RequestID, CreatedAt: entry.Time,
    }
    if err := db.WithContext(ctx).Create(&record).Error; err != nil {
        log.Error("write audit failed", "err", err)
    }
}
```

`AuditSink` 是函数类型，可封装数据库、Kafka 或外部审计服务。实现应快速返回并自行
处理失败和重试；同步数据库写入会增加业务请求延迟，关键审计建议通过 Outbox 发送。
若请求 Context 可能已取消，Sink 应使用带短超时的独立 Context，但不能因此无限拖延
响应。审计存储需要独立权限、保留周期、防篡改和访问审计，不能只依赖应用日志文件。

显式审计 GET：

```go
middleware.AuditLog(log, http.MethodGet, http.MethodPost)
```

审计不是完整业务日志系统。订单状态流转等领域历史仍应在业务事务中保存 before/after、
原因和操作者，确保与状态变更保持一致。

## 内置异步数据库 Sink

`audit` 包提供开箱即用的 GORM 存储与异步批量 Sink：

```go
store, err := audit.NewGormStore(db.DB)
if err != nil {
    return err
}
if err := store.AutoMigrate(); err != nil {
    return err
}
sink, err := audit.NewSink(store, audit.SinkOptions{
    QueueSize:     4096,
    BatchSize:     50,
    FlushInterval: time.Second,
    WriteTimeout:  5 * time.Second,
    MaxRetries:    2,
})
if err != nil {
    return err
}
app.Register(sink) // Name: audit-sink

router.Use(middleware.Audit(sink.Handler()))
```

行为：

- 请求线程只做非阻塞入队；后台按 BatchSize 或 FlushInterval 批量写库；
- 队列满时丢弃并累加 `Dropped()`，不会拖慢业务请求；应监控该计数；
- 写失败按 MaxRetries 指数退避重试，最终失败记录错误并丢弃该批；
- `Stop` 先停止接收新事件，再排空队列并等待写入完成；
- 审计写入使用独立 Context + WriteTimeout，不受请求取消影响；
- 表名 `rapidgo_audit_logs`，字段：时间、用户/租户、角色 JSON、方法、路由模板、状态、
  耗时、客户端 IP、RequestID；不保存请求/响应体。

查询：

```go
status := 403
records, total, err := store.List(ctx, audit.Filter{
    UserID: "alice", TenantID: "tenant-A",
    Method: "POST", PathPrefix: "/admin/",
    Status: &status,
    Since: &from, Until: &to,
    Offset: 0, Limit: 100,
})
```

- `PathPrefix` 对路由模板做前缀匹配（LIKE 通配符已转义）；
- Limit 默认 100、最大 1000；按 ID 倒序；
- 审计表会持续增长，生产必须设置保留周期/归档/分区，并限制查询权限；
- 审计记录应防篡改（只追加、独立账号、WORM/对象存储归档），不能只依赖应用数据库；
- 高可靠场景可用 Outbox 投递到专用审计系统；Sink 的队列丢弃策略适合“审计失败不能
  阻塞业务”的取舍，若合规要求零丢失，应改用同步/Outbox 并接受延迟。

## 保留与清理

`GormStore.PurgeBefore` 分批删除过期审计记录，避免一次大事务锁表：

```go
cutoff := time.Now().Add(-90 * 24 * time.Hour)
for {
    deleted, err := store.PurgeBefore(ctx, cutoff, 1000)
    if err != nil {
        return err
    }
    if deleted == 0 {
        break
    }
}
```

- `limit<=0` 使用 1000，最大 10000；
- 按 `created_at < cutoff` 和主键升序分批；
- 返回本次删除行数，循环到 0 即清理完成；
- 可由 cronx 定时执行，建议在低峰期运行；
- 审计保留周期应满足合规要求，清理前做好归档/备份。

## 自动维护任务

```go
maintenance, err := audit.NewMaintenance(audit.MaintenanceOptions{
    Store:     store,
    Target:    objects,
    Prefix:    "audit/",
    Retention: 90 * 24 * time.Hour,
    Interval:  24 * time.Hour,
    BatchSize: 1000,
})
if err != nil { return err }
app.Register(maintenance) // Start 立即执行一次，之后按 Interval 运行
```

- 每次按 `Retention` 计算 cutoff，调用 `Archive`；
- 归档写入失败会记录 ERROR 并保留源记录，下一轮重试；
- `Run(ctx)` 可手动触发；并发调用会串行化，避免同一批记录重复归档；
- 适合审计合规保留 + 对象存储归档的常规运维；
- 传入 `Metrics` 后输出：
  ```text
  app_archive_runs_total{kind="audit",result="ok"} 1
  app_archived_records_total{kind="audit"} 1200
  app_archived_objects_total{kind="audit"} 4
  app_archive_last_success_timestamp_seconds{kind="audit"} 1797000000
  ```

## 归档到对象存储

`GormStore.Archive` 将过期记录写成 NDJSON 对象后再分批删除：

```go
archived, err := store.Archive(ctx, objects, "audit/", cutoff, 1000)
```

- `objects` 为任意 `storage.Store`（本地、S3 等）；
- 每批生成 `<prefix>/<UTC时间>-<firstID>-<lastID>.ndjson`；
- 同时写入同名 `.sha256` sidecar（SHA-256 十六进制），用于归档完整性校验；
- 先 `Put` 成功再删除数据库记录，写入失败不会丢审计；
- 采用至少一次语义：删除失败后重跑可能产生重复归档，需按主键/ID 去重或接受重复；
- `batchSize<=0` 默认 1000，最大 10000；
- 可先归档再调用 `PurgeBefore`，或直接用 Archive 完成归档+清理。

校验归档对象：

```go
if err := audit.VerifyArchive(ctx, objects, "audit/20261212T005000.000000000-1-1000.ndjson"); err != nil {
    return err
}
```

`VerifyArchive` 流式计算 SHA-256，与 `.sha256` sidecar 比对；数据被篡改或缺 sidecar 时返回错误。

批量校验：

```go
count, err := audit.VerifyArchives(ctx, objects, "audit/")
```

要求目标实现 `storage.Lister`（Local/S3 均支持），按前缀分页遍历数据对象并跳过
`.sha256` sidecar；适合定时巡检。
