# 后台 Worker Pool

`worker.Pool` 提供固定并发度和有界内存队列，适合缩略图处理、缓存重建、非关键通知
等轻量后台任务。它实现 RapidGo Component，可直接交给 App 管理生命周期。

## 装配与提交

```go
pool, err := worker.New(worker.Options{
    Workers:        4,
    QueueSize:      256,
    MaxAttempts:    3,
    InitialBackoff: 100 * time.Millisecond,
    MaxBackoff:     time.Second,
    Logger:         log,
})
if err != nil {
    return err
}
app.Register(pool)

// 在 HTTP handler 或其他业务代码中提交；App 已调用 Start，不要重复启动。
err = pool.Submit(ctx, "resize-avatar", func(taskCtx context.Context) error {
    return resizeAvatar(taskCtx, userID, objectKey)
})
```

默认 4 个 worker、队列容量 256、MaxAttempts=1（不重试）。任务失败后按指数退避重试，
panic 会恢复为错误并进入相同重试流程。达到次数后记录错误，不影响其他 worker。

Submit 在队列满时阻塞形成背压，防止内存无限增长。应传入带超时的 Context；超时返回
后任务未入队。Task 接收的是 Pool 生命周期 Context，停机超时时会被取消，而不是调用方
HTTP 请求的 Context，因此需要跨请求使用的数据应在提交时复制。

## 最终失败回调

`OnFailure` 可在重试耗尽后记录死信、发送告警或调度补偿：

```go
pool, _ := worker.New(worker.Options{
    MaxAttempts: 3,
    OnFailure: func(name string, attempts int, err error) {
        log.Error("task exhausted", "name", name, "attempts", attempts, "err", err)
    },
})
```

attempts 包含首次执行，err 保留任务最终错误。回调在 worker goroutine 中同步执行，应快速
返回，耗时通知应投递到其他队列。回调 panic 会被恢复，不影响其他任务；成功任务和退避
期间停机取消不触发回调。该回调不是持久化死信，进程崩溃仍可能丢失通知，关键任务应使用
MQ + Outbox。

## 停机语义

正常 Stop：

1. 停止接收新任务，后续 Submit 返回 `ErrStopped`。
2. 等待正在进行的提交完成，确保已返回成功的任务全部进入队列。
3. 停止 worker 接收新任务，并排空已接受任务。
4. 等待 worker 退出或 Stop Context 到期。

Stop 超时会取消任务 Context 并返回错误。任务应监听 `taskCtx.Done()`；Go 无法强杀
忽略 Context 的函数，因此阻塞且不可取消的第三方调用仍可能拖延 goroutine 退出。

## 指标

```go
pool.WithMetrics(metrics.New(cfg.App.Name))
```

每 15 秒刷新：

```text
app_worker_active_tasks 2
app_worker_queue_depth 5
app_worker_succeeded_total 1000
app_worker_failed_total 2
app_worker_retries_total 7
```

`queue_depth` 持续升高说明消费能力不足；`failed_total` 表示耗尽重试的任务数。

## 可靠性边界

Worker Pool 是**单进程、非持久化**队列。进程崩溃、强制退出或 Stop 超时后，未完成任务
会丢失；多实例之间也不会自动分摊任务。以下场景应使用 MQ + Outbox：

- 订单、支付、库存等不可丢失任务。
- 需要跨实例扩展、独立部署消费者。
- 需要死信、长期重试、运维重放或消费位点。
- 任务执行时间显著长于服务发布停机窗口。

轻量任务可以使用 Pool，关键任务优先走 `outbox.Relay` 和 `mq.NewRetryHandler`。

## 单次任务超时

`TaskTimeout` 限制**每一次任务尝试**的执行时间，默认 0 表示不额外设置：

```go
pool, _ := worker.New(worker.Options{
    Workers: 4, MaxAttempts: 3, TaskTimeout: 5 * time.Second,
})
```

超时后任务 Context 返回 DeadlineExceeded，并按 MaxAttempts 和现有指数退避重试；正常
完成不会被延长。每次重试使用新的超时 Context，不是全部尝试共享一个总时限。

任务应监听 taskCtx.Done() 及时取消数据库、HTTP 等阻塞调用。与 Stop 一样，Go 无法
强杀忽略 Context 的函数；不可取消的第三方调用应使用其自身超时配置。后台批处理还应
拆分小批次，避免任务在发布停机窗口内长期占用 worker。

## 运行状态与积压监控

`pool.Stats()` 返回当前运行快照：

```go
stats := pool.Stats()
// stats.Workers：配置的 worker 数
// stats.Queue：当前队列中的任务数（并发近似值）
// stats.Active：正在执行的任务数（重试中的同一任务只算一次）
// stats.Stopped：是否已停止接收新任务
// stats.Succeeded：启动以来成功完成的任务数（重试后成功只计一次）
// stats.Failed：启动以来耗尽重试后最终失败的任务数
// stats.Retries：实际执行的重试次数（不包含首次尝试）
```

Queue 持续接近 QueueSize 说明生产速度超过消费能力，应增加 worker、优化任务或转向
MQ，而不是无限扩大内存队列。Active 长时间不降通常表示任务阻塞，可结合 TaskTimeout、
日志和 pprof 排查。停机后 Stopped=true，已接受任务仍会继续排空，Active/Queue 应逐步
归零。统计数据是并发近似快照，不作为精确审计或财务计数依据。
