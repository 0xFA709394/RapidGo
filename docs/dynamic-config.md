# 动态配置与热更新

`config.Dynamic` 把 YAML + `RAPIDGO_*` 环境变量配置包装成可热更新的容器：
文件变化后重新读取、严格校验，成功才原子替换；失败保留旧配置。它实现
`rapidgo.Component` 的 `Name/Start/Stop`，可直接注册到 App。

> 注意：热更新只影响主动调用 `Get()` 或订阅回调的代码。HTTP 监听地址、数据库连接、
> gRPC 端口等启动期组件不会自动重建；运行时参数（日志级别、限流阈值、开关等）
> 适合通过动态配置下发生效。

## 初始化

```go
level := &slog.LevelVar{} // 也可以来自 logx.NewWithLevelController

dynamic, err := config.NewDynamic("configs/config.yaml",
    config.WithDynamicInterval(10*time.Second),
    config.WithDynamicLogLevel(level),
)
if err != nil {
    log.Fatal(err)
}
app.Register(dynamic)
```

- `NewDynamic` 会立即加载并校验一次；文件缺失/非法、生产环境严格校验失败都会报错；
- `Start` 再加载一次并启动轮询；
- 轮询通过文件 mtime + size 判断变化，默认 30 秒；
- 环境变量 `RAPIDGO_<段>_<字段>` 每次重载都会重新应用，优先于 YAML；
  嵌套段继续追加，如 `RAPIDGO_HTTP_TLS_CERT_FILE`、`RAPIDGO_MQ_KAFKA_SASL_USERNAME`。

## 读取与订阅

```go
cfg := dynamic.Get() // 当前快照；请视为只读
if cfg.HTTP.AccessLog { ... }
```

`Get` 返回不可变快照指针，读操作无需加锁；不要修改返回的字段。

订阅重载：

```go
cancel := dynamic.Subscribe(func(cfg *config.Config) {
    limiter.SetRate(cfg.HTTP.RateLimit) // 伪代码：更新运行时组件
})
defer cancel()
```

- 回调按注册顺序执行；单个回调 panic 会被恢复并记录 error，不影响其他回调；
- 回调在重载 goroutine 中执行，不应长期阻塞；
- 取消订阅会把回调置空，之后不再调用。

## 日志级别

```go
logger, level := logx.WithLevelController(root, "info")
dynamic, _ := config.NewDynamic("configs/config.yaml",
    config.WithDynamicLogLevel(level),
)
```

重载成功后自动把 `config.log.level` 映射到 `slog.LevelVar`，无需重启即可切换
debug/info/warn/error。

## 重载语义

1. `os.Stat` 检测 mtime/size 变化；
2. `config.Load` 重新读取 YAML + 环境变量；
3. 按 `app.env == "prod"` 执行严格校验；
4. 校验通过后才原子替换当前快照；
5. 更新日志级别并通知订阅者。

任何一步失败都保留旧配置并记录 warning，下个周期继续重试。

## 手动重载

```go
if err := dynamic.Reload(); err != nil {
    log.Warn("reload failed", "err", err)
}
```

适合配置中心 webhook、SIGHUP 或管理端点触发；`Reload` 成功返回后 `Get` 即可看到新值。

## 边界

- 文件模式不是配置中心：多实例需要各自挂载同一份文件，或使用下方的 HTTP `Remote`；
- 只有读取 `Get()`/订阅者的代码会更新；启动期组件仍使用启动时配置；
- 配置文件属于可信输入，必须限制写权限；不要允许普通用户触发重载；
- 生产环境严格校验会在 JWT 密钥缺失、日志级别异常等情况下拒绝新配置，避免带病上线；
- 敏感配置仍应通过环境变量/密钥管理注入，热更新文件不要提交仓库。

## 与特性开关的关系

需要“按用户/租户灰度、百分比分流”请使用 `featureflag`；动态配置适合全局运行参数。
两者可以组合：动态配置改变功能的总开关，特性开关决定具体用户是否走新逻辑。

## HTTP 远程配置

除文件外，可用 `config.Remote` 从 HTTP(S) 端点轮询 YAML/JSON 配置，适合 Apollo/Nacos
网关或自建配置服务：

```go
remote, err := config.NewRemote("https://config.example.com/apps/order/config",
    config.WithRemoteHeaders(map[string]string{
        "Authorization": "Bearer " + os.Getenv("CONFIG_TOKEN"),
    }),
    config.WithRemoteInterval(15*time.Second),
    config.WithRemoteTimeout(5*time.Second),
    config.WithRemoteLogLevel(level),
)
if err != nil {
    log.Fatal(err)
}
app.Register(remote)

cfg := remote.Get()
```

- `NewRemote` 立即拉取并严格校验一次，失败直接返回错误；
- `Start` 启动轮询；每次 200 响应都会重新解析、校验并原子替换；
- 支持 `ETag` / `Last-Modified` 条件请求，304 时不解析、不触发订阅；
- 网络错误、非 2xx、非法 YAML、生产严格校验失败都会保留旧配置；
- `Reload()` 可手动触发（管理端点/webhook）；
- 订阅回调与 `Get()` 语义同 `config.Dynamic`；
- 默认超时 10s、响应体上限 10 MiB、轮询间隔 30s。

端点必须是 HTTPS（本地开发允许 HTTP），并应通过 Header 携带鉴权信息；
配置内容属于可信输入，限制端点写权限与访问令牌。远程配置只更新运行期参数，
HTTP 端口、数据库连接等启动期组件不会自动重建。

与文件模式一样，多实例会各自轮询；配置服务应提供一致版本/ETag。需要按用户/租户
灰度时使用 `featureflag`。
