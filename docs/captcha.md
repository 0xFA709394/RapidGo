# 图形验证码

`captcha` 包提供开箱可用的图形验证码：服务端生成随机字符并渲染 PNG，
答案只保存在服务端存储；客户端提交 `captcha_id` + 用户输入完成校验。
每次挑战无论成功失败都会被消费，天然限制暴力重试。

## 快速开始

```go
m, err := captcha.New(captcha.Options{
    TTL:    5 * time.Minute,
    Length: 4,
})
if err != nil {
    log.Fatal(err)
}

// 生成端点：GET /api/v1/captcha
router.GET("/api/v1/captcha", m.Handler())
```

响应沿用统一格式，`image` 可直接作为 `<img src>`：

```json
{
  "code": 0,
  "msg": "ok",
  "data": {
    "captcha_id": "9b2f...",
    "image": "data:image/png;base64,iVBORw0KGgo...",
    "expires_in": 300
  }
}
```

登录处理器中校验：

```go
type loginReq struct {
    Username  string `json:"username" validate:"required"`
    Password  string `json:"password" validate:"required"`
    CaptchaID string `json:"captcha_id" validate:"required"`
    Captcha   string `json:"captcha" validate:"required"`
}

func (h *AuthHandler) Login(c *httpx.Ctx) error {
    var req loginReq
    if err := c.Bind(&req); err != nil {
        return err
    }
    if err := h.Captcha.VerifyHTTP(c, req.CaptchaID, req.Captcha); err != nil {
        return err // 400 + "captcha expired" / "invalid captcha"
    }
    // ... 校验用户名密码
}
```

直接调用 `Verify(ctx, id, answer)` 可获得原始错误，便于 gRPC 或自定义响应：

```go
err := m.Verify(ctx, id, answer)
switch {
case err == nil:
case errors.Is(err, captcha.ErrExpired):
    // 过期、已使用或 ID 不存在
case errors.Is(err, captcha.ErrMismatch):
    // 答案错误（挑战同时被消费，需要重新获取）
default:
    // 存储不可用
}
```

校验忽略大小写与所有空白字符，适合用户手动输入。

## 多实例部署

默认使用进程内 `MemoryStore`，单实例足够。多实例或需要重启后仍可校验时，
使用 Redis 存储（依赖 `GETDEL`，要求 Redis 6.2+）：

```go
m, err := captcha.New(captcha.Options{
    Store: captcha.NewRedisStore(redisClient, "app:captcha:"),
})
```

`redisClient` 可为 `*redis.Client` 或任意 `redis.UniversalClient`；
也可复用框架 `cache.Client.Raw()`：

```go
store := captcha.NewRedisStore(cacheClient.Raw(), "captcha:")
```

自定义存储只需实现：

```go
type Store interface {
    Set(ctx context.Context, id, answer string, ttl time.Duration) error
    Take(ctx context.Context, id string) (answer string, ok bool, err error)
}
```

`Take` 必须是原子的「读取并删除」，否则并发校验可能重复成功。

## 配置项

| 字段 | 默认值 | 说明 |
|---|---|---|
| `TTL` | 5m | 有效期，上限 1h |
| `Length` | 4 | 字符数，3-10 |
| `Width` / `Height` | 180 / 64 | PNG 尺寸，最小 60x30，需容纳字符 |
| `CharScale` | 6 | 字模放大倍数，3-12 |
| `Alphabet` | `23456789ABCDEFGHJKLMNPQRSTUVWXYZ` | 字符集，至少 8 个且必须受支持 |
| `NoiseLines` / `NoiseDots` | 6 / 120 | 干扰线/噪点数量 |
| `Store` | `MemoryStore` | 答案存储 |
| `Generator` | crypto/rand 采样 | 自定义生成器，返回值长度必须等于 `Length` |

非法配置（尺寸放不下字符、字符集过短、TTL 过长等）在 `New` 时返回错误，
不会在运行时静默降级。

## 安全建议

- 验证码生成端点本身应做 IP/用户维度限流（可用 `httpx/middleware.RateLimit`），
  防止被刷爆存储或消耗 CPU。
- 校验失败会消费挑战，用户需重新获取；不要实现「失败可重试」的宽松逻辑。
- 内存存储默认上限 50000，达到上限先清理过期项、必要时淘汰随机项；
  高流量场景建议 Redis 并设置合理 TTL。
- 生产环境建议同时限制验证码 ID 长度（包内已拒绝超过 128 字符）并观察存储错误。
- 验证码只是补充手段，登录仍需密码策略、失败锁定与审计日志配合。
