# IM 服务（WebSocket 即时消息）

`im` 包基于 `wsx`（长连接中心）与 `mq`（跨节点扇出）提供生产可用的 IM 能力。

## 协议（JSON 帧）

客户端 → 服务端：

| type | 说明 | 字段 |
|---|---|---|
| `join` | 进入房间 | `room` |
| `leave` | 退出房间 | `room` |
| `chat` | 发送房间消息 | `room`，`data:{content,reply_to?}` |
| `ping` | 应用层心跳（presence 续期） | - |

服务端 → 客户端：

| type | 说明 |
|---|---|
| `ack` | 确认（joined/left/sent，含消息 ID） |
| `message` | 房间消息投递（`data:{id,from,payload,ts}`） |
| `presence` | 成员上下线（`data:{user_id,event,room}`） |
| `sync` | 进房历史同步（`data:{room,messages[]}`，升序） |
| `pong` / `error` / `bye` | 心跳应答 / 错误（业务码）/ 服务停机通知 |

## 安全

- **鉴权**：`im.auth_mode: token` + `im.WithAuthenticator(...)`（token 来自
  query `token` 参数或 `Authorization: Bearer` 头，返回 userID 并覆盖连接身份）。
  `query` 模式（默认）直接取 `uid` 参数，仅限开发环境——生产配置校验会拒绝。
- **限流**：`im.msg_rate`（单用户每秒上行消息上限，令牌桶突发 2 倍），超限回
  `error` 帧（业务码 42900）。
- **连接上限**：`im.max_conns` / `im.max_conns_per_user`，超出拒绝升级。
- **消息大小上限**：wsx 默认限制单帧消息 1 MiB，可用 `wsx.WithReadLimit` 调整；IM 使用
  `im.WithReadLimit` 透传。超过限制会关闭并注销连接，非正配置保留安全默认值。心跳参数
  同样需要正值，非法 WithPing 配置回退到 30s/60s，不会触发 ticker panic。
- **跨站握手防护**：WebSocket 默认使用同源 Origin 校验，普通 HTTP CORS 中间件不会代替
  这项检查。无 Origin 的非浏览器客户端保持兼容；前后端不同源部署时显式配置
  `im.WithAllowedOrigins("https://app.example.com")`，或使用 `im.WithOriginCheck` 自定义。
  不要为图方便恢复成无条件允许，否则恶意网站可能利用浏览器凭据建立跨站连接。

## 历史消息

`im.WithStore(im.NewGORMMessageStore(db))` 启用落库（模型 `im.StoredMessage`
需加入 AutoMigrate）。进房时按 `im.max_history_per_room` 同步最近消息（升序）；
消息 ID 为时间有序字符串，可用于 `since` 增量拉取。

## 在线状态

`PresenceStore` 接口：默认进程内实现（单机）；多节点用
`im.NewRedisPresence(rdbClient)`（TTL 自动过期，客户端 `ping` 心跳续期）。

## 横向扩容

所有节点订阅总线主题 `im.fanout`：

- **kafka**：不设消费组（各节点独立位点、从最新开始），消息广播到全部节点，
  按 nodeID 去重后投递本地房间成员——房间成员分布在任意节点均可收发。
- **memory**：单机开发默认。

## 端到端挂载

```go
imServer := im.NewServer(cfg.IM, bus, log,
	im.WithStore(im.NewGORMMessageStore(db.DB)),
	im.WithMetrics(m),
	im.WithAuthenticator(myJWTAuthenticator{}),
)
router.HandleRaw(http.MethodGet, cfg.IM.Path, imServer.Handler())
```

前端参考 `static/chat.html`（原生 WebSocket、断线重连、心跳、乐观渲染、历史渲染）。
