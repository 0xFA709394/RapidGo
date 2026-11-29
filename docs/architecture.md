# 架构总览

## 分层

```
┌────────────────────────── 业务工程（rapidgo new 生成）──────────────────────────┐
│  cmd/server        组件装配（唯一入口，全部显式可读）                            │
│  internal/
│    handler         HTTP 处理器（gen crud 生成点）                                │
│    model           GORM 模型（gen crud 生成点）                                  │
│    router          路由 + 中间件链装配                                            │
│    job / consumer  cron 任务 / MQ 消费者                                          │
│    grpcsvc         gRPC 业务服务实现（examples/grpc 注入）                         │
│    pb              buf generate 生成的 proto 代码                                  │
│  api/              proto 源文件（buf.gen.yaml 同级）                               │
│  configs/          YAML 配置（RAPIDGO_* 环境变量覆盖）                             │
└──────────────────────────────────────────────────────────────────────────────┘
                     │ 依赖（replace 本地联调 → 发布后指向版本号）
┌────────────────────────── 框架库 github.com/rapidgo/rapidgo ─────────────────┐
│  rapidgo           App 生命周期 / Component / FuncComponent                     │
│  config            默认值 → YAML → 环境变量三层叠加 + 校验                       │
│  logx              slog：console/json、文件轮转、组件级、请求上下文               │
│  errorsx           业务错误码 → HTTP status / gRPC code 映射                     │
│  httpx             net/http 增强路由 / Ctx / 统一响应 / Bind / 上传               │
│  httpx/middleware  recovery·requestid·accesslog·cors·timeout·ratelimit·jwt·     │
│                    securityheaders·metrics                                     │
│  orm               GORM：多驱动 / 慢查询日志 / Tx / 泛型 Repo[T]                  │
│  cache             Redis + 分布式锁（SET NX + Lua）                              │
│  cronx             cron：recover / 防重入 / 任务超时 / 分布式锁                   │
│  grpcx             gRPC：health·reflection·拦截器（recovery/log/auth/metrics）    │
│  wsx               WebSocket：连接注册 / 房间 / 心跳 / 广播 / 连接上限            │
│  mq                Bus 抽象：memory（广播）/ kafka（消费组，writer 复用）          │
│  im                IM：协议 / 私聊 / 历史 / presence / 跨节点扇出 / 管理端点      │
│  metrics / health / tracing   Prometheus / 探活聚合 / OTel                        │
└──────────────────────────────────────────────────────────────────────────────┘
```

## 组件生命周期

所有组件实现 `rapidgo.Component`（`Name/Start/Stop`）：

1. `Start` 按注册顺序执行，必须**非阻塞**（监听/连接就绪后立即返回）。
   HTTP 组件在 Start 内**同步建立监听**——端口冲突在启动阶段直接报错。
2. 全部就绪后 App 输出启动横幅（版本、环境、组件清单）。
3. 收到 SIGINT/SIGTERM 或外部 ctx 取消 → **逆序 Stop**，超时由
   `WithShutdownTimeout` 控制（默认 10s）。
4. 任一组件启动失败 → 回滚已启动组件（逆序 Stop）并返回错误。

`rapidgo.NewFuncComponent(name, start, stop)` 用于无状态启停逻辑
（如 tracing shutdown）。生产环境（`app.env=prod`）在 New 时执行严格
配置校验，安全项缺失直接拒绝启动。

## 请求链路（HTTP）

```
Recovery → RequestID(注入 req_id + logger) → AccessLog(client_ip)
→ CORS → SecurityHeaders → Timeout(首写生效语义)
→ 路由(ServeMux 增强) → Metrics(路由模板标签) → 业务 Handler
```

- Handler 签名 `func(*httpx.Ctx) error`：返回 error 即按统一格式响应
  （4xx WARN / 5xx ERROR 自动落日志）。
- 未匹配请求同样经过全局中间件（404 也带 req_id 与 access log）。
- WebSocket 端点经 `HandleRaw` 挂载，中间件包装器转发 `http.Hijacker`，
  Hijack 后超时兜底自动让位。

## 跨节点拓扑（IM / MQ）

- **MQ**：kafka 消费组横向扩容（同 group 分摊）；memory 总线为进程内广播
  （开发/单机）。生产者 writer 按 topic 复用，App 停机统一关闭。
- **IM**：房间消息与私聊均经总线主题 `im.fanout` 扇出——kafka 下各节点
  无消费组独立位点（广播语义、从最新开始），按 nodeID 去重；房间消息投递
  本地房间成员，私聊按 `To` 在持有该用户连接的节点投递。

## 设计约定

- **默认可运行**：sqlite + memory 总线，零外部依赖即可 `go run`；
  mysql/redis/kafka 通过配置切换，不上则不装配。
- **显式装配**：main.go 里所有组件一屏可见，没有隐藏的全局注册。
- **错误即值**：`errorsx.Error{Code,Msg}` 贯穿 HTTP/gRPC/日志三层映射，
  业务代码只关心业务码。
