# 运行时诊断端点

`diagnostics` 提供受保护的生产诊断能力：

- `net/http/pprof` CPU/内存/goroutine/block/mutex/trace
- `expvar` 运行时变量
- 构建版本、Go 版本、goroutine、内存、GC、运行时长等运行时信息

**Authorizer 必填**，避免将性能剖析、内存内容和命令行参数暴露给未授权请求。

## 初始化

```go
handler, err := diagnostics.New(diagnostics.Options{
    Prefix: "/debug",
    Authorize: func(r *http.Request) error {
        return auth.Check(r.Context(), auth.Requirement{Roles: []string{"admin"}})
    },
    MaxProfileSeconds: 30,
})
if err != nil {
    log.Fatal(err)
}
if err := handler.Register(router); err != nil {
    log.Fatal(err)
}
```

默认同时启用 pprof 与 expvar。只需其中一类时：

```go
pprofOnly, _ := diagnostics.NewPprof("/debug", authorize)
expvarOnly, _ := diagnostics.NewExpvar("/debug", authorize)
```

## 路由

| 路径 | 说明 |
|---|---|
| `/debug/pprof/` | pprof 索引与 profile 列表 |
| `/debug/pprof/profile?seconds=30` | CPU profile，默认 30s，受 MaxProfileSeconds 限制 |
| `/debug/pprof/trace?seconds=1` | 执行 trace |
| `/debug/pprof/goroutine` 等 | allocs/block/goroutine/heap/mutex/threadcreate |
| `/debug/pprof/cmdline` | 进程启动参数 |
| `/debug/pprof/symbol` | 符号查询 |
| `/debug/vars` | expvar |
| `/debug/info` | 版本/运行时/内存信息（统一响应 envelope） |

`/debug/info` 返回示例：

```json
{
  "code": 0,
  "msg": "ok",
  "data": {
    "version": "(devel)",
    "go_version": "go1.27.4",
    "goos": "linux",
    "goarch": "amd64",
    "module": "github.com/acme/app",
    "revision": "abc123",
    "build_time": "2026-01-01T00:00:00Z",
    "modified": false,
    "uptime_seconds": 3600,
    "goroutines": 42,
    "gomaxprocs": 8,
    "num_cpu": 8,
    "mem_alloc": 12345678,
    "mem_sys": 23456789,
    "heap_inuse": 3456789,
    "num_gc": 12
  }
}
```

## 安全建议

- 仅在生产内网或受网关保护的管理端口暴露，绝不要公开 `/debug`；
- 使用管理员角色/独立 scope 鉴权，并记录访问审计；
- pprof CPU profile、trace 会消耗资源并阻塞相应时长，按需开启并限制 seconds；
- `/debug/pprof/cmdline`、`/debug/vars` 可能包含敏感启动参数/业务变量；
- 自定义 Prefix 时 pprof 索引页的链接仍按 `/debug/pprof/...` 生成，建议保持默认 `/debug`；
- 诊断端点不是健康检查：业务探针继续使用 `health` 的 `/healthz`、`/readyz`。

## 构建信息

`/debug/info` 通过 `runtime/debug.ReadBuildInfo` 读取模块版本及 `vcs.revision`、
`vcs.time`、`vcs.modified`（使用 `go build` 且处于 VCS 中时可用）。发布构建建议
通过 ldflags 注入版本号，便于与日志/追踪关联。
