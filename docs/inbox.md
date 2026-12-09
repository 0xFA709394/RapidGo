# 数据库事务型 Inbox

`inbox.Store` 将消费记录和业务更新放在同一个数据库事务中，通过
`Consumer + EventID` 唯一约束防止重复提交，适合资金、库存、订单状态等强一致场景。

## 装配

```go
store, err := inbox.New(db.DB)
if err != nil {
    return err
}
if err := store.Migrate(ctx); err != nil {
    return err
}
```

也可以在应用迁移中登记 `inbox.Record`，表名为 `rapidgo_inbox_records`。多实例共享
同一数据库时，唯一约束由数据库保证，不依赖本地内存状态。

## 消费消息

```go
handler, _ := mq.NewRetryHandler(func(ctx context.Context, msg mq.Message) error {
    _, err := store.ConsumeMessage(ctx, "order-consumer", msg,
        func(ctx context.Context, tx *gorm.DB) error {
            var order model.Order
            if err := tx.First(&order, "number = ?", orderNumber).Error; err != nil {
                return err
            }
            if order.Status != "pending" {
                return errors.New("invalid order state")
            }
            return tx.Model(&order).Update("status", "paid").Error
        })
    return err
}, mq.RetryOptions{MaxAttempts: 3})
```

ConsumeMessage 默认读取 `mq.HeaderEventID`，缺失时返回 `ErrEventIDRequired`。也可以
调用 `Consume(ctx, consumer, topic, eventID, payload, fn)` 处理其他来源。

返回 `(executed, error)`：

- `true, nil`：本次实际执行并提交。
- `false, nil`：该消费者此前已提交同一事件，直接跳过。
- `false, error`：执行或提交失败，业务更新与消费记录均回滚，可安全重试。

相同 Consumer+EventID 但 Payload Hash 不同会返回 `ErrPayloadConflict`，帮助发现生产者
错误。不同 Consumer 可独立处理同一事件。

## 与 Redis 去重的选择

- `mq.NewIdempotentHandler` + Redis：适合普通通知、缓存同步等轻量事件，减少数据库写入。
- `inbox.Store`：适合业务本身就在关系数据库中更新，需要消费记录与业务同事务的场景。

Inbox 不能回滚外部 API、邮件、文件等进程外副作用。此类处理应在业务事务中记录状态，
通过 Outbox 异步执行，或实现可补偿操作。数据库 Commit 的结果可能存在网络不确定性，
但唯一事件记录会阻止已提交事件再次执行业务。

## 清理

```go
deleted, err := store.Prune(ctx, time.Now().Add(-30*24*time.Hour))
```

保留期必须覆盖 broker 最大重放周期和业务审计要求。高流量场景应定期批量 Prune，
并关注 Consumer+EventID 唯一索引体积。
