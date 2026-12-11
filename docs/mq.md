# 消息消费重试与死信

`mq.NewRetryHandler` 可包装任意 `mq.Handler`，为 memory 和 Kafka 消费者提供一致的
有限重试、指数退避与死信语义。它处理的是**单条消息在当前消费过程中的重试**，与
Outbox 的生产端可靠投递互补。

## 接入消费者

```go
handler, err := mq.NewRetryHandler(handleOrder, mq.RetryOptions{
    MaxAttempts:     5,
    InitialBackoff:  200 * time.Millisecond,
    MaxBackoff:      5 * time.Second,
    DeadLetterTopic: "order.created.dead",
    Publisher:       bus,
    Logger:          log,
})
if err != nil {
    return err
}

consumer := mq.NewConsumer(bus, "order-consumer", mq.SubscribeOptions{
    Topic:       "order.created",
    Group:       "order-service",
    Concurrency: 4,
}, handler, log)
app.Register(consumer)
```

默认最多处理 5 次，初始退避 100ms，最大退避 5s，每次退避翻倍。上下文取消会立即
中断等待，不拖延应用停机。重试只阻塞当前消息所在的消费工作者，其他 Kafka reader
或订阅者仍可继续处理。

## 永久错误

JSON 无法解析、必填字段缺失等不会因重试而恢复的错误，应标记为永久错误：

```go
func handleOrder(ctx context.Context, msg mq.Message) error {
    var order Order
    if err := json.Unmarshal(msg.Value, &order); err != nil {
        return mq.MarkPermanent(err)
    }
    return process(ctx, order)
}
```

永久错误不再消耗剩余重试次数，立即进入死信流程。未配置 `DeadLetterTopic` 时，
最终错误原样返回给总线；配置死信并成功发布后返回 nil，使 Kafka 提交原消息位点。
若死信发布失败，包装器返回发布错误，原消息位点不会提交。

## 重试与死信元数据

每次业务处理都会收到从 1 开始的 `mq.HeaderRetryAttempt`。包装器复制 Header map，
不会修改调用方原始消息。死信保留原消息的 Key、Value 和业务 Headers，并增加：

- `mq.HeaderOriginalTopic`：原 Topic。
- `mq.HeaderRetryAttempt`：实际处理次数。
- `mq.HeaderLastError`：最后一次错误。
- `mq.HeaderDeadLetteredAt`：UTC RFC3339Nano 时间。

应为死信 Topic 配置独立的告警和检查消费者；不要让同一处理器无条件再次消费并
投递到同一个死信 Topic，以免形成循环。

## 幂等仍然必要

重试意味着业务处理器可能看到同一消息多次。应结合 `outbox.EventIDHeader`、业务
唯一流水号或数据库唯一约束实现消费幂等。对于“处理成功但提交位点失败”的 MQ 场景，
重启后再次投递也是正常的至少一次语义。

## 消费幂等去重

`mq.NewIdempotentHandler` 可直接基于事件 ID 去重，默认读取 `mq.HeaderEventID`
（与 `outbox.EventIDHeader` 相同）。多实例共享 RedisStore，单实例开发可使用 MemoryStore：

```go
store, _ := idempotency.NewRedisStore(redisClient.Raw())
retryHandler, _ := mq.NewRetryHandler(handleOrder, mq.RetryOptions{
    MaxAttempts: 3, Publisher: bus, DeadLetterTopic: "orders.dead",
})
handler, _ := mq.NewIdempotentHandler(retryHandler, store, mq.IdempotencyOptions{
    Namespace: "order-consumer",
    TTL:       7 * 24 * time.Hour,
    LockTTL:   2 * time.Minute,
})
consumer := mq.NewConsumer(bus, "order-consumer",
    mq.SubscribeOptions{Topic: "orders", Group: "order-consumer"}, handler, log)
```

去重键为 `Namespace + Topic + EventID` 的 SHA-256。Namespace 必须是稳定的逻辑消费者
名称；不同消费组处理同一事件时应使用不同 Namespace。缺少事件 ID 返回
`ErrEventIDRequired`，不会静默按消息内容去重。自定义 KeyFunc 可读取供应商事件 ID。

并发的同一事件只执行一次，其他消费者等待完成结果。成功后 TTL 内重复消息直接返回
nil；业务失败释放租约，使当前或其他实例可以重试。相同事件 ID 但 Value 指纹不同会
返回冲突，帮助发现生产者错误。TTL 应覆盖 broker 和业务允许的最长重放周期。

推荐将 RetryHandler 放在内层、IdempotentHandler 放在外层：所有重试成功后才写完成
标记，最终失败时释放去重锁。死信发布成功属于处理完成，会正常记录去重结果。

去重存储仍不能替代数据库唯一约束：进程在业务提交后、Complete 前崩溃，恢复后可能
再次执行。资金、库存等强一致操作必须把事件消费记录和业务更新放在同一数据库事务中，
可直接使用[数据库事务型 Inbox](inbox.md)。

## Consumer 优雅停机

`mq.Consumer.Stop` 现在按以下顺序停机：

1. 设置停止标记，拒绝新的 handler 执行。
2. 关闭底层订阅并取消消费 Context，阻止继续拉取/派发消息。
3. 等待所有已经开始的 handler 返回。
4. 全部完成返回 nil，或 Stop Context 到期返回超时错误。

RetryHandler、Worker 等包装器应在退避和任务处理中监听 Context，以缩短停机时间。
对于 Kafka，停止提交新位点与等待当前 handler 可以保护正在处理的消息，但 broker 的
重平衡和提交语义仍需按至少一次投递设计。

忽略 Context 的 handler 无法被 Go 强制终止，Stop 超时后仍可能在后台执行；发布流程
应为其设置独立硬超时。不可丢失任务应使用持久 MQ、Inbox/Outbox 和业务幂等，不能仅
依赖停机等待。Consumer 停止后不可重新 Start，需要重新创建实例。

## MemoryBus 背压与关闭语义

MemoryBus 每个订阅者有 1024 条独立队列，Publish 非阻塞。队列满时返回
`ErrSubscriberQueueFull`，不再仅记录告警却向调用方报告成功。Outbox 会将该错误视为
发布失败并按退避重试；普通调用方也可检查 `errors.Is(err, mq.ErrSubscriberQueueFull)`
后降速或排队。

广播场景下其他健康订阅者可能已经收到同一条消息，因此重试仍可能重复投递，消费者
必须幂等。MemoryBus 仍是进程内、非持久化总线，进程退出后队列丢失，不替代 Kafka。

订阅 stop 和 Bus Close 会幂等关闭订阅 channel、唤醒消费 goroutine，并与 Publish
互斥避免 send-on-closed panic。Close 后 Publish/Subscribe 返回错误；已取消 Context 的
Publish 返回对应 Context 错误。

## MQ 就绪探活

`mq.BusComponent` 实现 `health.Checker`，可直接加入 `/readyz`：

```go
busComponent := mq.NewBusComponent(bus)
app.Register(busComponent)
healthReg.Register("mq", busComponent)
```

MemoryBus 在 Close 后探活失败；KafkaBus 通过 Metadata 请求验证至少一个 broker 可正常
响应，超时 3 秒并继承调用方 Context。探活失败会让 readiness 返回 503，避免新流量进入
无法发布或消费消息的实例。自定义 Bus 只要实现同名 `HealthCheck(ctx)` 也会被组件转发。

## Redis Streams 驱动

`mq.NewRedisBus` 使用内置 `redisx` 客户端的 Redis Streams，适合已有 Redis、
希望轻量持久化消息队列的部署：

```go
bus, err := mq.NewRedisBus(redisClient, mq.RedisBusOptions{
    StartFromNewest: false,             // 首次从历史开始；true 从 $ 开始
    ClaimIdle:       30 * time.Second,  // pending 消息重新领取阈值
    Block:           2 * time.Second,
    MaxLen:          100000,            // 可选：XADD MAXLEN ~（近似裁剪）
    ConsumerPrefix:  "order-worker",
}, log)
if err != nil {
    return err
}
app.Register(mq.NewBusComponent(bus))
```

### 语义

| 配置 | 语义 |
|---|---|
| `Group == ""` | 广播：每个订阅者独立游标，从 `StartFromNewest` 指定位置读取，不确认 |
| `Group != ""` | 消费组：同 group 多实例分摊消息，成功后才 `XACK` |
| 处理失败 | 不 ACK，消息留在 pending；空闲超过 `ClaimIdle` 后由 `XAUTOCLAIM` 重新投递 |
| 多副本 | 每个订阅者生成唯一 consumer 名，group 内自动负载均衡 |
| 消息 ID | `msg.ID` 为 Redis Stream ID（如 `1700000000000-0`） |

- `StartFromNewest` 只影响**首次创建 group** 的起点；group 已存在时由 Redis 位点决定；
- 广播模式 `Concurrency` 不生效（多个 reader 会重复消费），需要并发请使用 group；
- 处理成功但 `XACK` 失败会重试投递，消费者必须幂等；
- 处理失败会无限重试（没有自动死信），建议用 `mq.NewRetryHandler` 限制次数并投递死信，
  或在业务侧记录失败次数；
- `MaxLen` 近似裁剪会删除旧消息，未消费的历史可能丢失；关键场景请设置足够容量或关闭；
- `Close` 取消订阅并等待活跃 handler 退出；handler 应尊重 `ctx`；
- Redis 需 6.2+（`XAUTOCLAIM`），并妥善配置持久化/内存上限；
- `NewRedisBus` 使用调用方提供的 Redis 客户端，不会关闭该客户端。


## 消息大小上限

`mq.max_message_bytes` 通过 `mq.NewBus` 统一限制发布消息大小（默认 1 MiB）：

```yaml
mq:
  driver: kafka
  brokers: ["127.0.0.1:9092"]
  max_message_bytes: 1048576
```

- 超限返回 `mq.ErrMessageTooLarge`，不会写入 broker；
- 大小按 topic、key、value 和 headers 字节数合计；
- `0` 表示不限制；直接调用 `NewMemoryBus`/`NewKafkaBus`/`NewRedisBus` 不套用该限制；
- Kafka 自身的 `max.request.size`/broker 限制仍需配置，二者应保持兼容。

## 统一消费与重试配置

`config.MQ` 提供消费者并发和重试默认值，避免每个消费者各写一套：

```yaml
mq:
  consumer_concurrency: 4
  retry_max_attempts: 5
  retry_initial_backoff: 100ms
  retry_max_backoff: 5s
  dead_letter_topic: orders.dead
```

```go
handler, err := mq.NewRetryHandler(businessHandler, mq.RetryOptionsFromConfig(cfg.MQ, bus, log))
if err != nil {
    return err
}
consumer := mq.NewConsumerWithConfig(bus, cfg.MQ, "order-worker", "orders", handler, log)
app.Register(consumer)
```

- `NewConsumerWithConfig` 使用 `consumer_concurrency` 和 name 作为默认消费组；
- `RetryOptionsFromConfig` 映射最大尝试次数、退避与死信 topic；
- 配置死信 topic 时必须传入可发布的 `Bus`，否则 `NewRetryHandler` 返回错误；
- 零值仍由现有默认值兜底；负数配置在 `config.Validate` 阶段拒绝；
- 这些是进程内默认值，具体订阅仍可按 topic 覆盖 `SubscribeOptions`。

## 消费者健康检查

`mq.Consumer` 实现 `health.Checker`：

- 未 Start、已 Stop 或正在停机时返回错误；
- 运行中透传底层 Bus 的 `HealthCheck`；
- 可注册到 readiness：

```go
consumer := mq.NewConsumerWithConfig(bus, cfg.MQ, "order-worker", "orders", handler, log)
healthReg.Register("mq-orders", consumer)
app.Register(consumer)
```

这样消费者未启动或已停止时 `/readyz` 返回 503，负载均衡器不会继续向该实例转发流量。

## 消费指标

`mq.Consumer.WithMetrics(m)` 记录：

```text
app_mq_messages_total{result="ok",topic="orders"} 120
app_mq_messages_total{result="error",topic="orders"} 3
app_mq_handler_duration_seconds_count{topic="orders"} 123
```

```go
consumer := mq.NewConsumerWithConfig(bus, cfg.MQ, "order-worker", "orders", handler, log).
    WithMetrics(metrics.New(cfg.App.Name))
```

- 内存总线可额外输出订阅队列深度：
  ```go
  bus := mq.NewMemoryBus(log).WithMetrics(m)
  ```
  `mq_subscriber_queue_depth{topic="orders"}` 表示该 topic 全部进程内订阅队列长度；
- 耗时只统计 handler 执行时间，不含 broker 拉取与重试退避；
- 指标与 `/metrics` 共用内置 Prometheus 文本格式；
- 消费失败明细仍需结合访问日志、安全事件/死信队列分析。

## Redis Streams 积压

`RedisBus.Backlog(ctx, topic, group)` 返回运维积压视图：

```go
pending, err := redisBus.Backlog(ctx, "orders", "order-worker") // 消费组 pending 数
total, err := redisBus.Backlog(ctx, "orders", "")               // stream 长度
```

- 有 group 使用 `XPENDING` 摘要；
- 无 group 使用 `XLEN`；
- 适合接入定时任务/自定义指标，不替代 Redis 自身的监控；
- 只反映 Redis Streams，Kafka 积压需通过 Kafka 管理 API 采集。

## 积压健康检查

```go
busComponent := mq.NewBusComponent(bus).
    WithBacklogCheck("orders-dlq", "", 1000)
```

- 底层 Bus 需实现 `Backlog(ctx, topic, group)`：
  - MemoryBus：进程内订阅队列总深度
  - RedisBus：stream 长度 / pending
  - KafkaBus：topic 总量 / consumer lag
- `max<0` 关闭；`max=0` 只允许空积压
- 超过上限 readiness 失败
- 适合死信 topic 积压检查
- 每次检查写入 `mq_backlog{topic,group}` 指标，可接入面板/告警

## 死信指标

```go
retry, _ := mq.NewRetryHandler(handler, mq.RetryOptions{
    DeadLetterTopic: "orders-dlq",
    Publisher:       bus,
    Metrics:         metrics.New(cfg.App.Name),
})
```

```text
app_mq_dead_letters_total{topic="orders"} 3
```

按原始 topic 统计成功投递到死信的消息；死信发布失败不计数并返回错误。

## Kafka TLS 与 SASL

```yaml
mq:
  driver: kafka
  brokers: ["kafka.internal:9093"]
  kafka:
    tls:
      enabled: true
      ca_file: "/etc/kafka/ca.pem"
      cert_file: "/etc/kafka/client.pem"
      key_file: "/etc/kafka/client-key.pem"
      server_name: "kafka.internal"
      min_version: "1.2"
    sasl:
      mechanism: plain
      username: "${KAFKA_USERNAME}"
      password: "${KAFKA_PASSWORD}"
```

- TLS 支持自定义 CA、客户端证书（mTLS）、ServerName、最低 TLS 1.2/1.3；
- SASL 当前支持 `plain`，应始终与 TLS 同时启用，避免明文凭据；
- TLS/SASL 配置同时用于 Writer、Reader、Metadata 健康检查；
- 客户端证书支持热更新（文件 mtime 变化后新连接加载），CA 文件变更仍需重启；
- SCRAM 机制尚未接入，需要时可在 `mq.kafkaSecurity` 扩展。

## Kafka 积压

`KafkaBus.Backlog(ctx, topic, group)` 返回 Kafka lag：

```go
lag, err := kafkaBus.Backlog(ctx, "orders", "order-worker") // 消费组 lag
total, err := kafkaBus.Backlog(ctx, "orders", "")           // topic 消息总数
```

- 有 group：汇总各分区 `latest offset - committed offset`；
- 未提交 offset 的分区按 earliest offset 计算；
- 无 group：汇总各分区 `last - first`；
- 复用 Kafka TLS/SASL transport；
- 查询通过 metadata / list offsets / offset fetch 完成，适合低频巡检，不建议高频调用。

Kafka 积压依赖 broker 返回的 metadata 与 offset；Kafka 不可用时返回错误。

```go
kafkaBus.WithMetrics(metrics.New(cfg.App.Name))
```

每次成功查询输出：

```text
app_mq_kafka_backlog{group="order-worker",topic="orders"} 120
app_mq_kafka_backlog{group="",topic="orders"} 5000
```

健康检查可设置积压上限：

```go
kafkaBus.WithBacklogLimit("orders", "order-worker", 1000)
```

`HealthCheck` 在 metadata 探活后查询 backlog；超过上限时 readiness 失败。`Max<0`
表示不检查。低频健康检查会额外访问 broker，按需开启。
