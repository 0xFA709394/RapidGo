# 告警规则示例

框架内置了 HTTP、gRPC、安全事件、MQ、下游调用、归档任务和运行时指标。
`metrics.New(namespace)` 的 namespace 会作为指标前缀，示例规则使用 `rapidgo` 占位。

## Prometheus 规则

仓库提供 [deploy/alert-rules.yml](../deploy/alert-rules.yml)：

- HTTP 5xx 比例 > 5%（10m）
- HTTP p99 > 2s（10m）
- 安全拒绝事件升高
- 归档任务失败 / 48h 未成功
- MQ handler 错误率 > 10%
- 内存 MQ 队列深度 > 1000
- 下游 HTTP 5xx/网络错误与 p95 > 1s
- Notify/Webhook/SMS/Mail/Web Push 投递错误
- Worker 队列深度 > 1000
- Outbox 租约冲突
- Cron 任务错过预期执行
- 登录锁定激增 / 登录守卫存储错误
- Refresh Token 重放（复用）
- 消息进入死信 topic
- 数据库超时/取消、错误率、慢查询
- Redis 连接等待/命令错误
- Redis 慢日志被限流丢弃
- 缓存命中率持续低于 50%
- TOTP 验证码重放
- 频繁重复使用旧密码
- 弱密码拒绝激增
- 安全拒绝事件激增
- Outbox 续租失败
- TLS 证书/客户端 CA 即将过期
- 限流拒绝激增
- Outbox 租约冲突频繁
- Outbox 积压/失败事件
- Outbox 租约冲突频繁
- Outbox 积压/失败事件
- Kafka consumer lag
- MQ 积压检查阈值
- 安全事件导出观察者超时
- Goroutine > 5000、Heap > 1GiB

使用前替换 namespace，并按业务 SLO 调整阈值和 `for`。

`rapidgo new` 生成的项目已包含一份最小
[deploy/alert-rules.yml](../internal/scaffold/templates/project/deploy/alert-rules.yml.tmpl)，
以项目名作为指标前缀；可按需扩展为完整规则。

CI 会校验 `deploy/alert-rules.yml` 的分组、alert/expr、severity、annotations 以及括号平衡。

## 指标来源

| 指标 | 说明 |
|---|---|
| `*_http_requests_total` / `*_http_request_duration_seconds` | HTTP 请求 |
| `*_grpc_requests_total` / `*_grpc_request_duration_seconds` | gRPC 请求 |
| `*_security_events_total{protocol,reason}` | HTTP/gRPC 安全拒绝 |
| `*_mq_messages_total{result,topic}` | MQ handler 结果 |
| `*_mq_subscriber_queue_depth{topic}` | 进程内队列深度 |
| `*_http_client_requests_total{client,method,status}` | 下游调用 |
| `*_archive_runs_total{kind,result}` | 归档任务 |
| `*_archive_last_success_timestamp_seconds{kind}` | 归档最后成功时间 |
| `*_notify_deliveries_total{provider,result}` | 通知渠道 |
| `*_webhook_deliveries_total{result}` | Webhook |
| `*_sms_deliveries_total{provider,result}` | 短信 |
| `*_mail_deliveries_total{provider,result}` | 邮件 |
| `*_webpush_deliveries_total{result}` | Web Push |
| `*_worker_queue_depth` | Worker 队列 |
| `*_outbox_lease_conflicts_total` | Outbox 竞争 |
| `*_cron_next_run_timestamp_seconds{job}` | 下次执行时间 |
| `*_auth_events_total{event}` | 登录/刷新事件 |
| `*_mq_dead_letters_total{topic}` | MQ 死信 |
| `*_db_errors_total{kind}` | 数据库错误 |
| `*_db_slow_queries_total` | 慢查询 |
| `*_redis_pool_wait_count_total` | Redis 等待 |
| `*_redis_commands_total{result}` | Redis 命令 |
| `*_redis_slow_logs_dropped_total` | 慢日志丢弃 |
| `*_cache_hits_total` / `*_cache_misses_total` | 缓存命中 |
| `*_mq_kafka_backlog` | Kafka 积压 |
| `*_mq_backlog{topic,group}` | MQ 健康检查积压 |
| `*_security_export_observer_timeouts_total` | 导出观察者超时 |
| `*_outbox_lease_renew_failures_total` | Outbox 续租失败 |
| `*_tls_certificate_expiry_timestamp_seconds` | TLS 过期时间 |
| `*_tls_client_ca_expiry_timestamp_seconds` | 客户端 CA 过期时间 |
| `*_rate_limit_rejections_total{scope,reason}` | 限流拒绝 |
| `*_outbox_pending` / `*_outbox_failed` | Outbox 积压/失败 |

## Alertmanager 路由建议

```yaml
route:
  receiver: default
  routes:
    - matchers: [severity="page"]
      receiver: oncall
      repeat_interval: 30m
    - matchers: [severity="warning"]
      receiver: platform
      repeat_interval: 4h
```

- `page`：HTTP 5xx / p99、核心下游错误；
- `warning`：安全拒绝、MQ 积压、归档失败、资源升高；
- 告警应链接 Runbook，避免只给指标名；
- 低流量服务应使用 `increase` + 绝对阈值，避免比率因分母极小误报；
- 归档/安全事件告警应同时检查 `archive_last_success_timestamp_seconds`，防止任务静默停止。

## 边界

- 示例是起点，不替代压测与 SLO 评审；
- TLS 证书到期、数据库连接池、Redis 内存等需由外部 exporter 采集；
- 内存 MQ 队列指标仅适用于 `MemoryBus`，Kafka/Redis backlog 需额外适配。
