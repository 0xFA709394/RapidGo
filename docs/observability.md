# 可观测性（Metrics / Health / Tracing / Pprof）

## 业务自定义指标

```go
orders := m.RegisterCounter("orders_total", "Orders created.")
orders.Add(1)
m.RegisterGauge("queue_depth", "Queue depth.").Set(7)
m.RegisterHistogram("order_latency", "Order latency.", 0.1, 0.5, 1).WithLabelValues().Observe(0.2)
m.RegisterHistogramVec("payment_latency", "Payment latency.", []float64{0.1, 1}, "provider").
    WithLabelValues("stripe").Observe(0.3)
```

- 自动加应用 namespace
- 名称经 Prometheus 规范化
- 应在启动阶段注册
- 重复注册同名自定义指标、非法指标名/标签名会 panic，尽早暴露配置错误
- 与内置指标一起输出

## 性能基准

`go test ./metrics -bench . -benchmem`（Apple M4 参考）：

```text
BenchmarkRecordHTTP-10     223.7 ns/op   176 B/op   7 allocs/op
BenchmarkExposition-10     37130 ns/op 55557 B/op 445 allocs/op
```

指标写入为常量级；抓取成本随序列数增长，避免高基数标签。

## 指标命名空间

`metrics.New("my-app")` 会规范化为 `my_app`，数字开头会加 `app_` 前缀，确保符合
Prometheus 指标名规则；测试会校验 `/metrics` 中所有指标名与标签名合法，并要求每个样本都有 TYPE 声明、HELP 非空、数值可解析，且 HELP/TYPE 不重复；并发写入与抓取通过 race 测试。

## 指标（Prometheus）

`metrics.New(appName)` 创建指标集合（HTTP/gRPC 计数与延迟直方图、WS 在线连接数、
基础 Go 运行时指标），默认通过 HTTP 端点 `/metrics` 暴露
（`http.metrics_enabled: true`，由 `httpx.Server.WithMetricsEndpoint` 接入）。

指标实现位于框架内部，直接输出 Prometheus text exposition 0.0.4，不再依赖
`prometheus/client_golang`。支持 CounterVec/Gauge/HistogramVec、标签转义、默认延迟分桶
与运行时 `go_goroutines`/`go_memstats_*`/`process_start_time_seconds`。当前未实现
Prometheus 原生 Histogram exemplars、Summary、exemplar/OpenMetrics 完整规范与进程
CPU/RSS 全量指标；需要这些能力时可替换为官方客户端并通过同一 `Handler()` 接入。

HTTP 指标中间件按「方法 + 路由模式模板 + 状态码」打标签，天然低基数：

```
demo_http_requests_total{method="GET",route="GET /api/v1/users/{id}",status="200"} 42
demo_http_request_duration_seconds_bucket{method="GET",route="GET /api/v1/users/{id}",le="0.1"} 41
```

gRPC 通过 `grpcx.WithUnaryInterceptor(grpcx.NewUnaryMetrics(m))` 接入：

```
demo_grpc_requests_total{code="OK",method="/pkg.Svc/Method"} 7
```

Stream 同步通过 `grpcx.WithStreamInterceptor(grpcx.NewStreamMetrics(m))` 记录方法、最终
状态码和总耗时，并以 `demo_grpc_streams_active` 暴露当前活跃流数量。panic 在 Recovery
外层包装时也会正确记录为 Internal，不会误记 OK。

IM 在线连接数：`im.WithMetrics(m)` 上报 `demo_ws_connections`。

### 构建信息

```go
m := metrics.New(cfg.App.Name)
m.SetBuildInfo(rapidgo.Version, rapidgo.GitCommit)
```

```text
app_build_info{commit="abc123",go_version="go1.27.4",version="0.2.0"} 1
```

用于确认线上运行版本、对比发布记录、在 Grafana 中按版本过滤。
脚手架生成的 `cmd/server/main.go` 已默认调用。

### 健康探针指标

```go
healthReg := health.New().WithMetrics(m)
```

```text
app_health_ready 1
app_health_checks_total{name="db",result="ok"} 100
app_health_checks_total{name="redis",result="error"} 1
app_health_check_duration_seconds_count{name="db"} 100
```

HTTP/gRPC TLS 证书热更新后会回调并刷新
`tls_certificate_expiry_timestamp_seconds`；证书文件无效时保留旧证书。

`health_ready` 在 `SetReady(false)` 摘流时变为 0；依赖检查每次 `/readyz` 刷新。

高频探针可启用短 TTL 缓存：

```go
healthReg := health.New().WithCache(time.Second)
```

缓存会推迟故障发现，默认关闭；不建议用于强一致摘流场景。`Register` 新依赖会清空缓存。

依赖较多时可限制并发探活：

```go
healthReg := health.New().WithConcurrency(8)
```

默认不限制；超时/取消的等待项按失败返回。

单次探活总超时可配置：

```go
healthReg := health.New().WithTimeout(3 * time.Second)
```

默认 5s；Checker 应尊重 Context。

## 健康探针

| 端点 | 语义 | 判定 |
|---|---|---|
| `/healthz` | liveness，进程存活 | 恒 200 |
| `/readyz` | readiness，依赖可用 | 全部探活通过 200；任一失败 503 并列出失败项 |

所有探活响应统一设置 `Cache-Control: no-store`，避免代理或中间缓存复用旧结果影响
调度。全部依赖**并发探活**，总超时 5 秒或继承请求 Context；超时未完成项立即标记失败，
不会被最慢依赖串行拖长。单个 Checker 发生 panic 时会被隔离并转换为该依赖的失败结果，
其他依赖继续返回，readiness 响应 503 而不会导致进程崩溃。自定义 Checker 必须监听
Context，Go 无法强杀忽略取消的探活函数，仍应为其内部网络调用设置硬超时。

依赖注册：`healthReg.Register("db", db)`（`orm.DB` 与 `cache.Client` 已实现
`HealthCheck(ctx)`；`mq.BusComponent` 支持 memory 关闭状态与 Kafka Metadata 探活；
`storage.Local` 通过临时文件写入验证根目录可写；`SMTP.HealthCheck` 复用 TLS/认证连接
完成问候与 QUIT 且不发送邮件；`outbox.Relay` 支持表结构与 MaxPending 积压阈值探活；
自定义依赖实现 `health.Checker` 即可）。空名称和 nil Checker 会被忽略，避免配置遗漏
触发 panic；注册与检查可并发执行。

发布摘流可调用 `healthReg.SetReady(false)`，readiness 立即返回 503/draining，liveness
仍返回 200；恢复流量使用 SetReady(true)。HTTP 服务通过
`httpServer.WithHealthRegistry(healthReg)` 关联后，Start 成功自动恢复就绪，Stop 开始时
先标记未就绪再排空连接，让负载均衡器在端口关闭前摘除实例。

```yaml
http:
  drain_delay: 3s       # readiness 摘流后、关闭监听前的等待；默认 0
  shutdown_timeout: 10s # 包含 drain_delay 的总停机窗口
```

drain_delay 给负载均衡器传播未就绪状态留出时间，期间仍在监听的业务请求可以完成。
调用方 Context 或 shutdown_timeout 到期会结束等待并进入关闭流程，不会无限延迟停机。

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

## 请求 ID

RequestID 中间件透传合法的 `X-Request-ID`，并写入响应头、Context、访问日志和下游
HTTP Client。上游 ID 最多 128 个字符，只允许 ASCII 字母、数字、点、下划线和连字符；
空值或非法值自动替换为 UUID，避免超长或异常输入污染日志与链路标签。

访问日志默认 `AccessLog` 保留历史信任代理头行为；直连部署建议使用
`AccessLogWithOptions(log, AccessLogOptions{TrustProxy: false})`，仅记录 RemoteAddr，
避免客户端伪造 X-Forwarded-For 污染审计日志。只有可信反向代理会清洗并覆盖代理头时
才开启 TrustProxy。HTTP 配置中对应 `http.access_log_trust_proxy`，默认 false；Demo 和
新项目脚手架已使用该配置。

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

`cache.RedisLocker` 支持自动续约，默认每隔锁 TTL 的 1/3 执行一次；可通过
`Job.LockRenewInterval` 调整。续约失败会记录错误并取消任务 Context，任务必须监听取消并
尽快停止，避免锁丢失后继续写共享资源。续约 goroutine 在释放锁之前退出；普通自定义
Locker 不需要修改，未实现 RenewingLocker 时仍使用固定 TTL。

任务名称必须唯一，重复 Add/AddJob 会直接返回错误且不会改变已注册任务，确保手动执行、
日志、任务清单和分布式锁都能明确定位。

`cronServer.Jobs()` 按注册顺序返回 `JobInfo` 快照，包含名称、表达式、超时、续约间隔、
是否启用分布式锁和 `NextRun`，可直接用于管理接口。NextRun 在调度器启动前和停止后为
零值，不会把停止前的历史时间误报为下一次执行。快照不包含任务函数或锁实现。

可通过 `cronServer.Run(ctx, "cleanup")` 按名称同步手动执行，用于管理接口、CLI 或故障
重放；调度器尚未 Start 时也可调用。Run 复用任务超时、Locker 和日志，返回任务原始错误；
锁被其他执行者持有时返回 `cronx.ErrJobLocked`，任务 panic 转为 error。它不会改变下一次
调度时间。手动运行与调度触发之间不额外做进程内防重入，要求排他执行的任务应配置 Locker。

## 生产环境配置校验

`app.env=prod` 时启动强制校验：必须配置 `jwt.secret`（环境变量注入）、
IM 不得使用 `query` 鉴权模式、禁用 debug 日志级别等，违规直接启动失败。
