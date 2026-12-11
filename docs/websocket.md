# 内置 WebSocket（RFC 6455）

`websocket` 是框架内置的 WebSocket 实现，已替代 `gorilla/websocket`，供 `wsx`
连接中心与 IM 使用。

## 能力

- 服务端 HTTP Upgrade 握手（`Sec-WebSocket-Accept`、Origin 校验）
- 客户端 `Dialer` / `DefaultDialer`（ws/wss、TLS、自定义 Header）
- 文本/二进制消息、分片消息重组
- ping/pong 心跳、关闭帧与关闭码
- 客户端帧掩码、服务端帧不掩码
- 单条消息读取上限
- 并发写锁、读写截止时间
- 连接关闭错误 `CloseError` / `IsUnexpectedCloseError`

## 服务端

```go
upgrader := &websocket.Upgrader{
    ReadBufferSize:  4096,
    WriteBufferSize: 4096,
    // 默认同源校验；可自定义 CheckOrigin
}
http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
    conn, err := upgrader.Upgrade(w, r, nil)
    if err != nil {
        return
    }
    defer conn.Close()
    conn.SetReadLimit(1 << 20)
    conn.SetPongHandler(func(string) error { return nil })
    for {
        typ, data, err := conn.ReadMessage()
        if err != nil {
            return
        }
        _ = conn.WriteMessage(typ, data)
    }
})
```

`wsx` 已封装连接注册、房间、广播、心跳和 Origin 白名单；业务一般直接使用
`wsx.NewServer` 与 `im`，无需手动处理帧。

## 客户端

```go
conn, resp, err := websocket.DefaultDialer.Dial("wss://example.com/ws", http.Header{
    "Authorization": []string{"Bearer " + token},
})
if err != nil { ... }
defer conn.Close()
```

## 边界

- 不支持 `permessage-deflate` 压缩扩展；
- 不做子协议协商（`Sec-WebSocket-Protocol`）；
- 只实现 RFC 6455 数据/控制帧，不支持 WebSocket over HTTP/2；
- 分片消息在内存中重组，受 `SetReadLimit` 约束；
- 生产建议启用 TLS、Origin 白名单、认证/限流，并限制消息大小；
- 客户端 `Close()` 直接关闭 TCP；需要优雅关闭时先发送关闭帧。

## 安全

- 默认同源 `Origin` 校验；非浏览器客户端无 Origin 时放行；
- `CheckOrigin` 自定义时必须显式校验可信来源；
- 必须设置读限制，防止超大消息耗尽内存；
- 认证放在 Upgrade 前（JWT/API Key/query token），不要把敏感 token 写日志；
- 每个连接只允许一个读循环；写操作由框架互斥保护。
