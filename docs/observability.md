# 可观测性（Metrics / Health / Tracing / Pprof）

## 指标（Prometheus）

`metrics.New(appName)` 创建指标集合（HTTP/gRPC 计数与延迟直方图、WS 在线连接数、
Go 运行时与进程指标），默认通过 HTTP 端点 `/metrics` 暴露
（`http.metrics_enabled: true`，由 `httpx.Server.WithMetricsEndpoint` 接入）。

HTTP 指标中间件按「方法 + 路由模式模板 + 状态码」打标签，天然低基数：

```
demo_http_requests_total{method="GET",route="GET /api/v1/users/{id}",status="200"} 42
demo_http_request_duration_seconds_bucket{method="GET",route="GET /api/v1/users/{id}",le="0.1"} 41
```

gRPC 通过 `grpcx.WithUnaryInterceptor(grpcx.NewUnaryMetrics(m))` 接入：

```
demo_grpc_requests_total{code="OK",method="/pkg.Svc/Method"} 7
```

IM 在线连接数：`im.WithMetrics(m)` 上报 `demo_ws_connections`。

## 健康探针

| 端点 | 语义 | 判定 |
|---|---|---|
| `/healthz` | liveness，进程存活 | 恒 200 |
| `/readyz` | readiness，依赖可用 | 全部探活通过 200；任一失败 503 并列出失败项 |

依赖注册：`healthReg.Register("db", db)`（`orm.DB` 与 `cache.Client` 已实现
`HealthCheck(ctx)`；自定义依赖实现 `health.Checker` 即可）。

## 链路追踪（OpenTelemetry）

```yaml
trace:
  enabled: true
  endpoint: "localhost:4317"   # OTLP gRPC
  sample_ratio: 1.0
  insecure: true
```

`tracing.Init` 初始化全局 TracerProvider（未启用时零开销直通）：

- HTTP：`router.Use(tracing.HTTPMiddleware(tp))`（W3C tracecontext 传播，
  span 名取路由模式模板）
- gRPC：`grpcx.WithServerOption(tracing.GRPCServerHandler(tp))`
- 停机：`app.Register(rapidgo.NewFuncComponent("tracing", nil, traceShutdown))`

未配置 OTel Collector 时请保持 `enabled: false`。

## Pprof

```yaml
http:
  pprof_enabled: true   # 挂载 /debug/pprof 系列端点
```

仅用于排查（goroutine/heap/profile 等），生产环境务必内网隔离或网关拦截。

## 错误日志

处理器返回的 error 会自动记录（含 req_id、路由模板、业务码、错误信息）：
- HTTP 状态 >= 500 → `ERROR` 级别（含底层 cause）
- 其他 → `WARN` 级别

## 慢查询日志

`db.slow_query_threshold`（默认 200ms）以上的 SQL 打 `WARN`；数据库错误打
`ERROR`；普通 SQL 仅 `debug` 级别输出（生产默认静默）。

## 分布式锁与定时任务

多实例部署时，定时任务用 Redis 锁保证单节点执行：

```go
locker := &cache.RedisLocker{Client: cacheClient}
cronServer.AddJob(cronx.Job{
	Name:    "cleanup", Spec: "0 3 * * *",
	Timeout: 10 * time.Minute, Locker: locker,
	Fn: cleanupFn,
})
```

## 生产环境配置校验

`app.env=prod` 时启动强制校验：必须配置 `jwt.secret`（环境变量注入）、
IM 不得使用 `query` 鉴权模式、禁用 debug 日志级别等，违规直接启动失败。
