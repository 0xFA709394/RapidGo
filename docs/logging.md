# 日志脱敏

`logx.RedactLogger` 可在现有 slog Logger 外增加字段脱敏，保留 console/json、文件轮转
和输出目标，降低密码、Token 等敏感信息落盘风险。

## 启用

```go
base := logx.New(logx.Options{Level: "info", Format: "json", Output: "./data/app.log"})
logger := logx.RedactLogger(base)
app, err := rapidgo.New(rapidgo.WithLogger(logger))
```

自定义 Handler 也可以使用 `logx.RedactingHandler(handler)`。处理器支持 Enabled、Handle、
WithAttrs、WithGroup 和嵌套 LogValuer/Group，脱敏后字段统一为 `[REDACTED]`。

默认识别规范化后的 password、password_hash、secret、client_secret、token、
access_token、refresh_token、jwt、authorization、api_key、credential、cookie、
set-cookie、session、card_number、cvv 等名称，忽略大小写及 `_-. ` 分隔差异。

```go
logger.Info("login",
    "password", rawPassword,               // [REDACTED]
    "auth", slog.GroupValue(
        slog.String("access_token", token), // 嵌套字段同样脱敏
    ),
)
```

## URL 与 Header

url、uri、request_url、callback_url 等属性会额外处理查询参数：

```go
safe := logx.RedactURL("https://example.com/callback?code=ok&token=secret")
// https://example.com/callback?code=ok&token=%5BREDACTED%5D

safeHeader := logx.RedactHeader(req.Header) // 返回副本，不修改原 Header
```

RedactURL 只遮蔽敏感查询参数，路径和其他参数保留；无法解析的 URL 返回
`[INVALID_URL]`，避免原样记录。Header 副本可安全用于错误日志和审计。

## 边界

脱敏按字段名执行，**不会扫描或重写任意消息字符串**。以下方式仍可能泄露秘密：

```go
logger.Info("login with password " + rawPassword) // 不要这样记录
logger.Info("request body", "body", string(body)) // 不要记录原始认证/支付报文
```

正确做法是不记录原始密码和 Body，只记录用户 ID、请求 ID、业务状态等必要字段。
审计、排障需要额外数据时应先建立明确的允许清单和脱敏规则，不要依赖“看起来不敏感”。
日志文件仍需访问权限、加密备份、保留周期和安全删除。

## ORM SQL 与驱动错误脱敏

GORM Trace 默认调用 `orm.RedactSQL`，将单引号和 PostgreSQL dollar-quoted 字符串字面量
统一替换为 `[REDACTED]`，避免密码、Token 等参数进入慢查询、debug SQL 和错误日志。

```text
INSERT INTO users(name,password) VALUES([REDACTED],[REDACTED])
```

表名、操作类型、行数和耗时仍保留用于排障；`$1` 等位置参数不会被误删。数据库错误
文本也执行同样处理，减少 duplicate key 等消息泄露。由于无法可靠识别所有方言中的
敏感值，框架采用“所有字符串字面量都脱敏”的保守策略，而不是只隐藏 password 字段。
不要通过自定义 GORM logger 或业务日志绕过这一层，仍应避免记录完整认证报文。

## 运行时日志级别控制

`logx.NewWithLevelController` 创建可动态调整级别的 Logger 和并发安全 `slog.LevelVar`：

```go
logger, level := logx.NewWithLevelController(logx.Options{
    Level: "info", Format: "json", Output: "./data/app.log",
})

// 临时排障，无需重启：
level.Set(slog.LevelDebug)
logger.Debug("debug enabled")

// 恢复：
level.Set(slog.LevelInfo)
```

底层 Handler 保持 debug，使后续可以动态降级；初始级别取 Options.Level。WithAttrs、
WithGroup 和组件子 Logger 共享同一个 LevelVar，设置会全局生效，不能只影响单个请求。

已有 Logger 可用 `WithLevelController(logger, "info")` 包装，但其原 Handler 必须允许
debug，否则外层无法绕过底层过滤。LevelVar 支持并发读写，适合控制面或运维接口动态
调整；该接口必须加管理员权限和审计，避免普通用户放大日志量或隐藏异常。

## 内置日志轮转

`logx.New` 的 `Output` 指向文件时使用框架内置轮转 writer，不再依赖 lumberjack：

```go
logger := logx.New(logx.Options{
    Level:      "info",
    Format:     "json",
    Output:     "/var/log/app/app.log",
    MaxSizeMB:  100, // 单文件上限
    MaxBackups: 7,   // 保留历史文件数
    MaxAgeDays: 30,  // 0=不按时间清理
    Compress:   true,
})
```

- 写入前检查大小，超过上限先轮转；
- 历史文件命名 `<file>.<YYYYMMDD-HHMMSS.NNNNNNNNN>`，压缩后追加 `.gz`；
- 按修改时间清理超过 MaxAgeDays 或超过 MaxBackups 个的备份；
- 目录自动创建；打开失败时退回 stderr，避免启动 panic；
- writer 使用互斥锁，支持 slog 并发写入。

边界：不支持按小时/天定时轮转、外部信号触发轮转、异步写队列；需要这些能力时可替换
`Output` 为自定义 `io.Writer` 或使用专用日志采集器。
