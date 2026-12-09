# Server-Sent Events（SSE）

`httpx.SSE` 提供基于普通 HTTP 的单向实时事件流，适合通知、任务进度、股票行情和
流式文本。它比 WebSocket 更简单，浏览器原生 `EventSource` 可自动重连。

## 推送事件

```go
func (h *Handler) Events(c *httpx.Ctx) error {
    stream, err := c.SSE()
    if err != nil {
        return err
    }
    ticker := time.NewTicker(20 * time.Second)
    defer ticker.Stop()

    for {
        select {
        case <-c.R.Context().Done():
            return nil
        case event := <-h.events:
            if err := stream.Send(httpx.SSEvent{
                ID:    event.ID,
                Event: event.Type,
                Data:  event.Payload,
                Retry: 3 * time.Second,
            }); err != nil {
                return nil // 客户端断开或连接写失败。
            }
        case <-ticker.C:
            if err := stream.Comment("heartbeat"); err != nil {
                return nil
            }
        }
    }
}
```

`c.SSE()` 设置 `text/event-stream`、禁止缓存和代理缓冲，并立即 Flush 首包。
字符串和 []byte Data 原样发送，其他类型自动 JSON 编码；多行内容会按 SSE 规范拆成
多个 `data:` 行。每次 Send/Comment/Retry 都立即 Flush。

- ID 供浏览器 Last-Event-ID 重连恢复使用。
- Event 对应客户端具名事件监听。
- Retry 设置客户端重连毫秒数，可单独调用 stream.Retry。
- Comment 用于心跳，建议 15～30 秒一次，避免代理空闲断连。
- ID、Event、Comment 禁止换行，避免协议字段注入。
- SSE 对象不可在多个 goroutine 并发写入，应使用单一事件循环或加锁。

## 超时与反向代理

长连接不能使用普通 API 的短超时。SSE 可通过 SetWriteTimeout 在每次事件、Comment
心跳和 Retry 前自动延长写截止时间，无需把其他 API 的 Server.WriteTimeout 同步放大：

```go
stream, err := c.SSE()
if err != nil {
    return err
}
if err := stream.SetWriteTimeout(30 * time.Second); err != nil {
    return err
}
// 后续每次 Send/Comment/Retry 都会重新计算 30 秒写截止时间。
```

传 0 可清除写截止时间，负数或不支持截止时间的 ResponseWriter 返回错误。该续期只处理
socket 写入，不会延长 Timeout 中间件或业务 Context 的生命周期，这些仍应按最长连接时间
配置。负载均衡和 CDN 必须允许流式响应并关闭缓冲，`X-Accel-Buffering: no` 已默认设置。

## 客户端与可靠性

浏览器可直接使用：

```javascript
const events = new EventSource('/api/v1/events');
events.addEventListener('progress', event => console.log(JSON.parse(event.data)));
```

SSE 是单向推送，不替代需要双向实时协议的 WebSocket。进程内事件通道在重启后会丢失，
关键通知应持久化事件 ID，并在重连时按 Last-Event-ID 补发；跨节点场景可通过 MQ
扇出。公网 SSE 同样必须使用 TLS、鉴权和合理的单用户连接数限制。
