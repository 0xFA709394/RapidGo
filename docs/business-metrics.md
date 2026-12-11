# 业务指标埋点示例

框架的 `metrics.Metrics` 支持注册业务 Counter/Gauge/Histogram，并与内置指标一起暴露。
建议在启动阶段注册，业务代码持有句柄。

## 注册

```go
m := metrics.New(cfg.App.Name)

ordersCreated := m.RegisterCounter("orders_created_total", "Orders created.")
orderErrors := m.RegisterCounterVec("order_errors_total", "Order errors.", "reason")
orderLatency := m.RegisterHistogramVec("order_latency_seconds", "Order handling latency.",
    []float64{0.01, 0.05, 0.1, 0.5, 1, 5}, "status")

srv := httpx.NewServer(cfg.HTTP, log).
    WithMetrics(m).
    WithMetricsEndpoint(m.Handler())
```

## 写入

```go
ordersCreated.Inc()
orderErrors.WithLabelValues("invalid").Inc()
started := time.Now()
// handle order...
orderLatency.WithLabelValues(status).Observe(time.Since(started).Seconds())
```

## PromQL

创建速率：

```promql
sum(rate(app_orders_created_total[5m]))
```

错误比例：

```promql
sum(rate(app_order_errors_total[5m]))
/
clamp_min(sum(rate(app_orders_created_total[5m])), 1e-9)
```

p95 延迟：

```promql
histogram_quantile(0.95,
  sum by (le) (rate(app_order_latency_seconds_bucket[5m])))
```

## 设计建议

- 指标名用 `_total` 结尾表示累计量；
- 延迟用秒，直方图按业务分位设置 bucket；
- 标签值保持低基数（reason、status、provider），不要放用户 ID/订单号；
- 注册集中在启动/依赖注入阶段，避免请求路径重复注册；
- 业务指标命名空间与框架一致，便于告警与面板复用；
- 需要高基数分析时用日志/追踪，不要用 Prometheus 标签。

## 相关

- [observability.md](observability.md)
- [slo.md](slo.md)
