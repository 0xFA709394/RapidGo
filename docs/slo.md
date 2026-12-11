# SLO 与错误预算

本文给出基于框架内置指标的 SLO 起点。阈值必须按业务压测、依赖和用户预期调整。

## SLI 定义

| SLI | 指标 |
|---|---|
| HTTP 可用性 | `http_requests_total{status!~"5.."}` / 全部 |
| HTTP 延迟 | `http_request_duration_seconds` p99 |
| gRPC 可用性 | `grpc_requests_total{code="OK"}` / 全部 |
| 外发成功率 | `notify/sms/mail/webpush/webhook_deliveries_total{result="ok"}` / 全部 |
| 数据库错误率 | `db_errors_total` / `db_queries_total` |
| 缓存命中率 | `cache_hits_total` / (`hits + misses`) |

## 示例 SLO

```yaml
http_availability: 99.9% / 30d
http_p99: < 500ms / 30d
grpc_availability: 99.9% / 30d
outbound_success: 99% / 7d
```

错误预算：

```text
budget = (1 - SLO) × 总请求数
burn_rate = 错误率 / (1 - SLO)
```

- 1h burn rate > 14.4：快速消耗（约 2 天耗尽 30 天预算）
- 6h burn rate > 6：中速
- 3d burn rate > 1：慢速

## PromQL 示例

HTTP 可用性：

```promql
sum(rate(app_http_requests_total{status!~"5.."}[5m]))
/
clamp_min(sum(rate(app_http_requests_total[5m])), 1e-9)
```

HTTP p99：

```promql
histogram_quantile(0.99,
  sum by (le) (rate(app_http_request_duration_seconds_bucket[5m])))
```

外发成功率：

```promql
sum(rate(app_webhook_deliveries_total{result="ok"}[5m]))
/
clamp_min(sum(rate(app_webhook_deliveries_total[5m])), 1e-9)
```

多窗口燃烧率告警（以 99.9% SLO、1h/5m 双窗口为例）：

```promql
(
  sum(rate(app_http_requests_total{status=~"5.."}[1h]))
  /
  clamp_min(sum(rate(app_http_requests_total[1h])), 1e-9)
) > 14.4 * 0.001
and
(
  sum(rate(app_http_requests_total{status=~"5.."}[5m]))
  /
  clamp_min(sum(rate(app_http_requests_total[5m])), 1e-9)
) > 14.4 * 0.001
```

## 使用建议

- 先定义用户可感知的 SLI，再选阈值；
- 低流量服务用绝对错误数 + 比率，避免小分母抖动；
- 告警分 page/warning，page 只给真正影响用户的事件；
- 每次发布后观察 burn rate，而不是只看瞬时 5xx；
- 错误预算耗尽时冻结非必要变更；
- 面板见 [dashboards.md](dashboards.md)，规则见 [alerting.md](alerting.md)。

## 边界

- 内置指标只覆盖框架层，业务 SLI 需自行埋点；
- 多实例需在 Prometheus 侧按 job/instance 聚合；
- 网络/网关层错误可能不会到达应用，需要入口层指标。
