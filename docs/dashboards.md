# Grafana 面板

仓库提供 [deploy/grafana-dashboard.json](../deploy/grafana-dashboard.json)，覆盖：

- HTTP 请求量/状态码、p99、活跃请求
- gRPC 请求量、活跃 unary/stream
- 数据库连接池与等待
- Redis 连接池、命令 p95/错误
- MQ handler 结果、内存队列深度、Kafka backlog
- Outbox 状态
- TLS 证书/客户端 CA 剩余天数
- 限流拒绝与发布耗时
- 审计/安全事件归档与安全拒绝
- 下游 HTTP 错误/延迟
- 外发通道：Notify/Webhook/SMS/Mail/Web Push
- 外发通道 p95 延迟
- 外发通道成功率
- HTTP/gRPC 成功率
- 缓存命中率与命中/未命中速率
- 登录守卫事件
- HTTP 5xx 状态码分布
- gRPC 非 OK code 分布
- MQ 死信速率
- 数据库错误/查询 p95/慢查询
- MQ 积压与死信速率
- 安全拒绝事件
- TOTP/密码安全事件
- 导出观察者超时
- Outbox 租约续期
- Outbox 状态
- TLS 证书/客户端 CA 剩余天数
- 限流拒绝
- Worker 活跃/队列
- 上传分片与会话生命周期
- Build Info
- Outbox 尝试次数分布
- 归档对象增长（objects/day、records/day）
- Go goroutine/heap

## 导入

CI 会校验 dashboard JSON、面板标题唯一性、targets 与 gridPos。

`rapidgo new` 生成的项目已包含 `deploy/grafana-dashboard.json`，覆盖 HTTP、Outbox、
归档、DB、Redis、MQ 与 Worker，可直接导入后扩展。

1. Grafana → Dashboards → Import；
2. 上传 JSON；
3. 选择 Prometheus 数据源；
4. 把 `namespace` 变量改为 `metrics.New(namespace)` 的前缀（默认 `app`）。

## 建议

- 面板中的 p95/p99 使用 `histogram_quantile`，需要 Prometheus 抓取 `/metrics`；
- 低流量服务优先看绝对值和 `increase`，避免分位数抖动；
- 告警规则见 [alerting.md](alerting.md)；
- 归档对象成本可基于 `archived_objects_total` 和对象存储单价估算：
  `objects/day × 单价 × 保留天数`，同时计入请求/流量费用；
- 面板是起点，按业务 SLO 增删。
