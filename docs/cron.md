# 定时任务（内置 cron）

`cronx` 自带 cron 表达式解析与调度器，不再依赖第三方 cron 库。能力包括：

- 标准 5 字段表达式与 `@hourly`/`@daily`/`@every` 等描述符
- 配置时区（IANA）
- 任务级 recover、防重入（SkipIfStillRunning）
- 任务超时、Redis 分布式锁与锁续约
- 任务状态/下次执行时间查询、按名称手动执行

## 表达式

```text
┌───────────── 分钟 0-59
│ ┌─────────── 小时 0-23
│ │ ┌───────── 日 1-31
│ │ │ ┌─────── 月 1-12 或 JAN-DEC
│ │ │ │ ┌───── 星期 0-7（0/7=周日）或 SUN-SAT
│ │ │ │ │
* * * * *
```

支持：

- `*`、`?`、列表 `a,b`、范围 `a-b`、步长 `*/n` / `a-b/n` / `a/n`
- 月/星期英文名（`JAN`、`Monday`）
- 星期范围回绕（如 `FRI-MON`）
- 描述符：`@yearly/@annually`、`@monthly`、`@weekly`、`@daily/@midnight`、`@hourly`
- `@every 30s`、`@every 1h30m`（支持秒级间隔）

日（DOM）与星期（DOW）同时受限时采用 **OR** 语义：例如 `0 0 13 * FRI` 在每月 13 日
**或** 每周五执行。

不支持秒字段（6 字段）、`L/W/#` 扩展、`CRON_TZ`；秒级任务请用 `@every`。

## 使用

```go
srv := cronx.NewServer(config.Cron{Enabled: true, Timezone: "Asia/Shanghai"}, log)
if err := srv.AddJob(cronx.Job{
    Name:    "report",
    Spec:    "0 9 * * MON-FRI",
    Timeout: 2 * time.Minute,
    Fn:      generateReport,
}); err != nil { ... }
app.Register(srv)
```

- `AddJob` 在登记时校验表达式与重名；
- `Jobs()` 返回任务定义与 `NextRun`（调度器未启动/已停止时为零值）；
- `Run(ctx, name)` 手动同步执行，复用超时和分布式锁；
- 分布式锁由 `Job.Locker` 提供，支持续约接口；锁被其他节点持有时返回
  `cronx.ErrJobLocked`；
- 同一任务上一次未结束时调度器跳过本次执行；
- 停机时等待正在执行的任务，受 `Stop` 的 Context 超时约束。

## 指标

```go
server := cronx.NewServer(cfg.Cron, log).WithMetrics(metrics.New(cfg.App.Name))
```

```text
app_cron_runs_total{job="cleanup",result="ok"} 24
app_cron_runs_total{job="cleanup",result="error"} 1
app_cron_runs_total{job="cleanup",result="skipped"} 0
app_cron_duration_seconds_count{job="cleanup"} 25
app_cron_next_run_timestamp_seconds{job="cleanup"} 1797000000
```

`next_run_timestamp_seconds` 在 Start 时初始化，每次运行结束后更新；可用
`time() - next_run_timestamp_seconds` 判断任务是否错过执行。

`skipped` 表示分布式锁被其他节点持有；`error` 包含任务失败、锁错误和 panic。

## 时区

`config.Cron.Timezone` 为空时使用系统本地时区，否则用 `time.LoadLocation` 加载
IANA 时区（如 `Asia/Shanghai`）。表达式始终按该时区解释，夏令时切换由 Go 的
`time` 处理。
