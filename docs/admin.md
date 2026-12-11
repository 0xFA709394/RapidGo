# 管理端点

`admin` 提供受保护的管理端点，用于查看定时任务、手动执行任务、查看 Worker
统计与聚合健康检查。**必须显式提供 Authorizer，默认不开放任何管理接口。**

## 初始化

```go
manager, err := admin.New(admin.Options{
    Prefix: "/admin",
    Authorize: func(r *http.Request) error {
        // 要求已认证且角色包含 admin（也支持 Permissions/AnyPermissions）
        return auth.Check(r.Context(), auth.Requirement{Roles: []string{"admin"}})
    },
    Jobs:       cronServer,
    Worker:     workerPool,
    Health:     healthRegistry,
    RunTimeout: 30 * time.Second,
})
if err != nil {
    log.Fatal(err)
}
if err := manager.Register(router); err != nil {
    log.Fatal(err)
}
```

- `Authorize` 返回 `errorsx` 错误时按其 HTTP 状态/业务码写统一响应；
- 至少配置 `Jobs`、`Worker`、`Health` 之一；
- `Prefix` 默认 `/admin`；
- 同一 Handler 只能注册一次。

## 路由

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/admin/cron` | 任务定义、超时、锁配置与下次执行时间 |
| POST | `/admin/cron/{name}/run` | 同步手动执行任务，复用任务超时与分布式锁 |
| GET | `/admin/worker` | Worker 并发/队列/活跃/成功/失败/重试统计 |
| GET | `/admin/health` | 聚合依赖探活；失败返回 503 与逐项错误 |

手动执行是同步的：耗时任务会占用 HTTP 请求；不要在高峰对长任务频繁触发。
任务被分布式锁占用返回 409，任务不存在返回 404，任务执行失败返回 500 并记录原因。

## 示例

```bash
curl -H "Authorization: Bearer $TOKEN" https://api.example.com/admin/cron
curl -X POST -H "Authorization: Bearer $TOKEN" \
  https://api.example.com/admin/cron/report/run
curl -H "Authorization: Bearer $TOKEN" https://api.example.com/admin/worker
```

## 安全建议

- 生产环境必须通过认证 + 管理员角色/独立管理网络暴露，绝不能公开挂载；
- 不要复用业务 JWT 的普通用户权限；使用独立 scope/角色；
- 管理操作应写审计日志（谁在何时执行了哪个任务），并限制执行频率；
- 健康检查错误可能包含依赖地址/连接信息，只对可信管理员开放；
- 手动执行任务前确认幂等性，避免重复扣款/重复发送等副作用；
- 建议将 `/admin` 仅挂在内网端口或通过网关限制来源 IP。
