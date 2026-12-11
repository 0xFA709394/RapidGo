# HTTP 服务加固

`httpx.Server` 在生产环境提供以下基础防护，均可通过 `config.HTTP` 配置。

## 超时

```yaml
http:
  read_timeout: 15s
  write_timeout: 15s
  idle_timeout: 60s
  read_header_timeout: 10s
  shutdown_timeout: 5s
  drain_delay: 3s
```

- `read_header_timeout`：限制请求头读取时间，防 slowloris；默认 10s；
- `read_timeout` / `write_timeout`：单请求读写总时限；
- `idle_timeout`：keep-alive 空闲连接回收；
- `drain_delay`：readiness 摘流后等待负载均衡器传播；
- `shutdown_timeout`：优雅停机总窗口。

## 请求体上限

```yaml
http:
  max_body_bytes: 8388608 # 8 MiB；0=不限制
```

服务器级请求体上限，在路由前生效：

- `Content-Length` 超限立即返回 413；
- chunked 请求由 `http.MaxBytesReader` 在读取时限制；
- 结合 `Bind` 时统一返回 `errorsx.CodePayloadTooLarge`（413）。

上传路由的文件上限可能大于此值；生产配置应让 `max_body_bytes` 覆盖上传上限，或设为 0
并在上传路由/网关单独限制。也可在自定义 Router 上使用
`middleware.BodyLimit(maxBytes)`。

## 请求头上限

```yaml
http:
  max_header_bytes: 1048576
```

默认 1 MiB。Go 服务端会在该值上附加约 4 KiB 的 bufio 余量；超过时返回 431。

## 静态文件

`Router.HandleFileServer("/static/", dir)` 使用安全包装：目录请求只允许 `index.html`，
不会输出目录列表，并拒绝路径中以 `.` 开头的文件/目录，避免误暴露 `.env`、备份或隐藏文件；
同时支持 GET 与 HEAD，并使用 `os.Root` 阻止符号链接逃逸静态目录。
`HandleFileServerWithCache` 或 `http.static_cache_control` 可设置 `Cache-Control`。

## TLS

```yaml
http:
  tls:
    cert_file: "/etc/tls/server.crt"
    key_file: "/etc/tls/server.key"
    client_ca_file: "/etc/tls/client-ca.pem"  # 可选：mTLS
    require_client_cert: true                 # 需要 client_ca_file
    min_version: "1.2"
```

- 证书在 `Start` 监听前同步加载，证书/私钥错误会立即返回，不会出现端口已开但 TLS 不可用；
- 运行期证书/私钥文件 mtime 变化后，下一次 TLS 握手自动加载新证书（热轮换）；
  加载失败保留旧证书，避免轮换中断；
- `cert_file` 与 `key_file` 必须同时配置；
- 配置 `client_ca_file` 后启用客户端证书校验；`require_client_cert: true`
  要求所有 TLS 连接提供由该 CA 签发的客户端证书（mTLS）；
- 客户端 CA 文件按 mtime 热加载，轮换 CA 后新握手自动使用新证书池；
- `min_version` 仅支持 `1.2`（默认）或 `1.3`；
- 启用 TLS 时自动支持 HTTP/2（由标准库 `ServeTLS` 配置）。

## 活跃请求指标

`middleware.Metrics(m)` 除请求计数/延迟外，输出当前活跃请求数：

```text
app_http_inflight_requests 3
app_http_request_bytes_count{route="/api/orders"} 120
app_http_response_bytes_count{route="/api/orders"} 120
```

可用于观察过载、配合 `max_inflight_requests` 判断是否接近上限。

## 连接数上限

```yaml
http:
  max_conns: 10000 # 0=不限制
```

通过带信号量的监听器限制同时打开的 TCP 连接；超出上限的新连接由内核 backlog 排队，
而不是继续消耗应用内存。慢客户端/大量 keep-alive 空闲连接也会占用槽位，应同时配置
`read_header_timeout`、`read_timeout` 和 `idle_timeout`。

## 过载保护

```yaml
http:
  max_inflight_requests: 2000 # 0=不限制
```

服务器级并发上限，超过后立即返回：

- HTTP 503
- `Retry-After: 1`
- 业务码 `errorsx.CodeUnavailable`

该限制包住整个路由（含 metrics），在请求进入业务前快速失败，避免慢下游/大流量耗尽
内存、Goroutine 和数据库连接池。也可在自定义 Router 上使用
`middleware.InflightLimit(n)` 或 `httpx.InflightLimit(n)`。阈值应结合压测和
`http.max_open_conns` 设置，不能替代限流和熔断。

## 异步 Serve 错误与就绪降级

`Start` 只负责完成监听并启动 Serve goroutine；运行期 Serve 异常通过：

```go
select {
case err := <-srv.Errors():
    // 记录/告警；readiness 已自动置为未就绪
case <-srv.Done():
    // Serve goroutine 已退出
}
```

- 非 `http.ErrServerClosed` 的 Serve 错误会写日志、将关联 readiness 置为
  `SetReady(false)`，并向 `Errors()` 发送首个错误；
- `Done()` 在 Serve goroutine 退出后关闭；`Stop` 会等待它，确保端口真正停止；
- 通过 `WithListener` 可注入已创建的 `net.Listener`（测试、Unix socket、继承 FD）；
  该监听器由 `http.Server`/`Stop` 负责关闭。

## 相关防护

- 全局/按 IP 限流见 [rate-limit.md](rate-limit.md)；
- 安全响应头/CSP/HSTS 见 [security-headers.md](security-headers.md)；
- 请求体绑定上限见 `BindOptions.MaxBodyBytes` 与上传配置；原始 Body 路由可挂
  `middleware.BodyLimit(maxBytes)`；超限统一返回 `CodePayloadTooLarge`（413）；
- 停机摘流见 [observability.md](observability.md) 的 readiness 章节。
