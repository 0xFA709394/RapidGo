# 事务型 Outbox

## 适用场景

业务接口通常既要更新数据库，又要发布领域事件。若先提交数据库再直接调用 MQ，
进程可能在两步之间退出，造成“订单已创建但事件丢失”。Outbox 把业务记录和消息
写入同一个数据库事务，再由 `outbox.Relay` 后台投递，消除这个一致性缺口。

## 装配

```go
bus, _ := mq.NewBus(cfg.MQ, log)
relay, _ := outbox.New(db.DB, bus, outbox.Options{
    PollInterval:  time.Second,
    RetryBackoff:  time.Second,
    MaxBackoff:    time.Minute,
    LeaseDuration:      30 * time.Second,
    LeaseRenewInterval: 10 * time.Second, // 0 = LeaseDuration/3
    BatchSize:     100,
})

db.AutoMigrate(&outbox.Event{})
app.Register(db, relay, mq.NewBusComponent(bus))
```

`db` 必须先于 `relay` 注册。也可以提前调用 `relay.Migrate(ctx)` 建表；生产环境
建议将 `Event` 纳入项目既有的数据库迁移流程。`relay.Start` 会先做轻量表结构查询，
缺表或连接失败会直接拒绝启动，而不是在后台隐藏配置错误；消息发布仍在后台执行，
不会阻塞 Stop 取消在途发布。
多个应用实例可同时运行 Relay，数据库条件更新和租约会避免多个实例同时领取同一条正常事件。
发布期间 Relay 会按 `LeaseRenewInterval` 续租，避免慢速下游导致租约过期后被其他实例重复领取；
续租失败不回滚已发布消息，最终仍以 `lease_token` 条件更新保证幂等。
指标：`outbox_lease_renewals_total`、`outbox_lease_renew_failures_total`。

## 在业务事务中写入

```go
err := db.Tx(ctx, func(tx *gorm.DB) error {
    order := model.Order{Title: "new order", Amount: 99}
    if err := tx.Create(&order).Error; err != nil {
        return err
    }
    payload, _ := json.Marshal(order)
    return relay.Enqueue(ctx, tx, mq.Message{
        Topic: "order.created",
        Key:   []byte(strconv.FormatUint(uint64(order.ID), 10)),
        Value: payload,
        Headers: map[string]string{"tenant": "acme"},
    })
})
```

事务回滚会同时撤销业务数据和消息；事务提交后 Relay 会自动轮询并发布。也可以
在请求或服务中显式调用 `relay.Flush(ctx)` 立即处理一批，而不是等待下一个轮询周期。

## 投递语义与消费者幂等

Relay 提供**至少一次**投递：MQ 发布成功后若进程在标记数据库记录前退出，恢复后
可能再次发布同一事件。消费者必须幂等，不能把“恰好一次”作为业务前提。

每次 `Enqueue` 都生成稳定 UUID，并通过 `outbox.EventIDHeader` 对应的消息头
`x-rapidgo-event-id` 传递。消费者可在业务事务中保存该 ID 并建立唯一约束：

```go
func consume(ctx context.Context, msg mq.Message) error {
    eventID := msg.Headers[outbox.EventIDHeader]
    return db.WithCtx(ctx).Transaction(func(tx *gorm.DB) error {
        // 将 eventID 写入消费记录（唯一索引），业务更新与去重记录同一事务提交。
        // 唯一键冲突表示已处理，直接返回 nil。
        return nil
    })
}
```

常规事件可使用 `mq.NewIdempotentHandler` 基于该 Header 自动去重并合并并发消费，
详见[消费幂等去重](mq.md#消费幂等去重)。

发布失败后按 `RetryBackoff` 指数退避，最大为 `MaxBackoff`，不会阻塞同批其他消息。
`LastError`、`Attempts` 和 `NextAttemptAt` 会记录在事件行中。已发布事件可定期清理：

```go
deleted, err := relay.Prune(ctx, time.Now().Add(-7*24*time.Hour))
```

消费端可使用 `mq.NewRetryHandler` 增加有限重试和死信投递，详见
[消息消费重试与死信](mq.md)。

注意：Outbox 保证数据库提交与发布动作之间的可靠衔接，端到端可靠性仍取决于 MQ
的确认语义、持久化配置和消费者幂等实现。框架的 memory 总线适合开发，不是持久化 MQ。

## 指标

```go
relay.WithMetrics(metrics.New(cfg.App.Name))
```

后台轮询每 15 秒刷新：

```text
app_outbox_events{state="pending"} 12
app_outbox_events{state="published"} 900
app_outbox_events{state="failed"} 1
app_outbox_events{state="leased"} 0
```

`pending` 持续增长说明投递跟不上或下游不可用；`failed` 需要人工 `RetryNow`。

发布尝试另有：

```text
app_outbox_publish_total{result="ok"} 900
app_outbox_publish_total{result="error"} 2
app_outbox_publish_duration_seconds_count 902
app_outbox_lease_conflicts_total 0
app_outbox_attempts_count 902
```

`outbox_attempts` 记录事件完成/失败时的尝试次数，可观察重试分布；
`lease_conflicts` 表示多实例并发领取同一事件时的冲突，通常应接近 0；
持续升高可结合轮询间隔、批量大小和实例数评估竞争程度。

## 监控与人工恢复

Relay 提供状态统计和单事件运维入口：

```go
stats, err := relay.Stats(ctx)
// stats.Pending：全部未发布（含处理中）
// stats.Published：已发布历史
// stats.Failed：有最近错误且未发布
// stats.Leased：仍在有效租约内的事件

event, err := relay.Get(ctx, eventID) // 查看 Attempts、LastError、NextAttemptAt 等
```

Pending/Failed 持续增长通常表示 broker、数据库或消费者链路异常，应设置告警，而不是
只看进程是否存活。Leased 用于排查其他实例是否正在处理，租约过期后仍会自动恢复。

需要人工立即重试失败事件时：

```go
if err := relay.RetryNow(ctx, eventID); err != nil {
    // ErrEventNotFound：不存在、已发布或尚未进入失败状态。
}
```

RetryNow 清除旧租约并将 NextAttemptAt 改为当前时间，保留 LastError 供诊断；下一次
轮询或 Flush 会处理。已发布或不存在的事件返回 ErrEventNotFound。人工恢复接口必须
加管理员权限和审计，避免普通用户反复触发消息。

## 就绪探活与积压阈值

`Relay.HealthCheck(ctx)` 可直接注册到 readiness：

```go
relay, _ := outbox.New(db.DB, bus, outbox.Options{MaxPending: 10000})
healthReg.Register("outbox", relay)
```

探活复用启动时的表结构校验，缺表或连接失败返回错误；同时检查 Pending，超过
MaxPending（默认 10000）时返回错误，避免消息持续积压的实例仍被判定为健康。
阈值应结合业务正常峰值、实例容量和发布窗口设置，不要用小阈值把正常削峰误判为故障。
