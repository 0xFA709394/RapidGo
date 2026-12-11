# 开放 API 请求签名（HMAC-SHA256）

`signature` 为 B2B/开放平台接口提供请求签名与防重放：

- HMAC-SHA256 对方法、路径、查询串、key ID、时间戳、nonce、请求体摘要签名
- 时间戳容忍窗口 + nonce 一次性使用
- 服务端中间件验签并恢复 Body，业务可继续 `Bind`
- 客户端 `Signer` 自动写入签名头
- 静态密钥表支持热添加/轮换；nonce 支持内存与 Redis（多实例）

> 签名保证完整性与调用方身份，不提供机密性；生产必须使用 HTTPS。

## 协议

默认请求头：

| Header | 说明 |
|---|---|
| `X-Signature-Key` | 密钥 ID |
| `X-Signature-Timestamp` | Unix 秒 |
| `X-Signature-Nonce` | 随机一次性字符串（≤128） |
| `X-Signature` | 十六进制 HMAC-SHA256 |

待签名原文（每行一个字段）：

```
METHOD
PATH
CANONICAL_QUERY
KEY_ID
TIMESTAMP
NONCE
SHA256(body)  // 小写十六进制
```

- `PATH` 为 URL EscapedPath（空为 `/`）；
- `CANONICAL_QUERY` 为 `url.Values.Encode()`，参数按键排序，参数顺序变化不影响签名；
- 请求体摘要对原始字节计算；GET/空体为空字节的 SHA256。

## 服务端

```go
keys, _ := signature.NewStaticKeyStore(map[string]string{
    "client-1": os.Getenv("CLIENT1_SIGNING_SECRET"),
})
redisClient := redisx.NewClient(redisx.Options{Addr: os.Getenv("REDIS_ADDR")})
nonces := signature.NewRedisNonceStore(redisClient, "sig:nonce:")

verifier, err := signature.HMACVerifier(signature.VerifierOptions{
    Keys:         keys,
    Nonces:       nonces,
    Tolerance:    5 * time.Minute,
    MaxBodyBytes: 10 << 20,
})
if err != nil {
    log.Fatal(err)
}

router.POST("/open/orders", handler.CreateOrder, verifier)
```

- 验签成功后才登记 nonce，避免攻击者消耗合法 nonce；
- 时间戳超出容忍窗口返回 401；
- nonce 重复返回 401；
- 请求体超过 `MaxBodyBytes` 返回 413；
- 成功后恢复 `r.Body`，`c.Bind` 可正常读取；
- 密钥 `Set/Delete` 可在运行时轮换，旧 key 保留到调用方迁移完成。

自定义 Header（兼容已有调用方约定）：

```go
headers := signature.HeaderNames{
    KeyID: "X-Api-Key", Timestamp: "X-Api-Ts",
    Nonce: "X-Api-Nonce", Signature: "X-Api-Sign",
}
verifier, _ := signature.HMACVerifier(signature.VerifierOptions{
    Keys: keys, Headers: headers,
})
```

## 客户端

```go
signer, err := signature.NewSigner("client-1", os.Getenv("SIGNING_SECRET"))
req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
if err := signer.Sign(req, body); err != nil { ... }
resp, err := http.DefaultClient.Do(req)
```

或让 Signer 读取并恢复 `req.Body`：

```go
req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
if err := signer.SignRequest(req); err != nil { ... }
```

- `Sign` 需要显式 body 字节，适合已序列化的请求；
- `SignRequest` 适合 `http.Request` 已有 Body 的场景；
- 客户端与服务器必须使用相同的 Header 名称与密钥；
- 时钟需 NTP 同步，否则可能因时间戳窗口被拒绝。

## 防重放

- nonce 必须是不可预测的随机值（默认 crypto/rand 16 字节十六进制）；
- nonce 存储 TTL 为时间戳容忍窗口的 2 倍；
- 单实例使用 `MemoryNonceStore`；多实例使用 `RedisNonceStore`（SET NX + TTL）；
- 时间戳窗口内重放会被 nonce 拦截；窗口外重放会被时间戳拦截。

## 安全建议

- 密钥至少 16 字节，生产建议 32 字节高熵随机值；按调用方隔离并支持轮换；
- 使用 HTTPS，签名头不要写入日志；
- `MaxBodyBytes` 按接口设置，防止大 Body 占用内存；
- 签名不能替代授权：仍需校验调用方对资源/租户的权限；
- 关键写接口继续使用 Idempotency-Key/业务幂等，签名只保证请求未被篡改与重放；
- 如需机密性，另加 TLS/字段级加密（cryptox）。
