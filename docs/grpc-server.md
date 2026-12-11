# gRPC 服务加固

`config.GRPC` 提供服务端消息大小、并发流、连接年龄与 keepalive 配置。零值表示使用
grpc-go 默认值。

```yaml
grpc:
  enabled: true
  addr: ":9090"
  max_recv_msg_size: 4194304      # 4 MiB
  max_send_msg_size: 4194304
  max_concurrent_streams: 100
  keepalive_time: 2m
  keepalive_timeout: 20s
  max_connection_idle: 5m
  max_connection_age: 30m
```

- `max_recv_msg_size` / `max_send_msg_size`：限制单个 gRPC 消息，超限返回
  `ResourceExhausted`；
- `max_concurrent_streams`：单连接并发流上限，防止单连接耗尽服务端资源；
- `max_conns`：同时打开的 TCP 连接上限；0 不限制，超出后由内核 backlog 排队；
- `keepalive_*`：服务端 HTTP/2 keepalive 与超时；
- `max_connection_*`：空闲/最大连接年龄，配合负载均衡实现连接轮转；
- 时间字段与大小字段不能为负数，配置校验会拒绝。

TLS/mTLS 仍由 `grpc.tls` 配置：服务端证书热更新，客户端 CA 按 mtime 热加载，
支持强制客户端证书；
HTTP/gRPC 均支持证书文件热更新，文件 mtime 变化后新握手使用新证书，加载失败保留旧证书。
服务默认注册 health 与可选 reflection；`auth_token` 可启用 metadata Bearer 鉴权，
health 方法自动放行。

## 安全事件

```go
srv := grpcx.NewServer(cfg.GRPC, log,
    grpcx.WithSecurityEventSink(func(ctx context.Context, event grpcx.SecurityEvent) {
        securitySink.Send(event) // 快速返回或异步落库
    }),
)
```

默认记录：

- `Unauthenticated` → `unauthorized`
- `PermissionDenied` → `forbidden`
- `ResourceExhausted` → `resource_exhausted`

事件包含 method、code、user/tenant、peer 和 metadata `x-request-id`。
`grpcx.WithSecurityMetrics(m)` 可同时输出 `*_security_events_total{protocol="grpc",reason}`。
也可直接使用
`grpcx.SecurityLog(log)` 作为 Sink 输出 WARN 日志。安全事件拦截器放在 recovery 之后、
业务/鉴权之前，能观察内层鉴权拒绝。

## 异步 Serve 错误与停机

- `Errors()`：异步 Serve 异常的首个错误；
- `Done()`：Serve goroutine 退出后关闭；
- `WithListener(net.Listener)`：注入自定义监听器（测试、Unix socket、继承 FD）；
- 非正常 Serve 错误会把 gRPC health 根服务置为 `NOT_SERVING`；
- `Stop` 等待 Serve goroutine 退出，确保监听器关闭。

## 与 HTTP 的边界

HTTP 侧的 `max_inflight_requests` 不覆盖 gRPC；gRPC 的过载保护应结合
`max_concurrent_streams`、限流拦截器和下游连接池设置。

## 验证

修改后至少运行：

```bash
go test ./grpcx/ ./config/ -race -count=1
go build ./...
```
