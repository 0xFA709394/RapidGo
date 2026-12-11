# 分布式 ID 生成

`idgen` 提供三类 ID：

| 类型 | 形态 | 适用场景 |
|---|---|---|
| Snowflake | 有序 64 位整数 | 订单号、消息 ID、数据库主键 |
| ULID | 26 位 Crockford Base32 字符串 | 需要字符串且按时间排序的场景 |
| RandomString | 自定义字符集随机串 | 邀请码、短期令牌、文件名 |

## Snowflake

```go
gen, err := idgen.NewSnowflake(3) // 节点编号 0-1023，每个实例必须唯一
if err != nil {
    return err
}
id, err := gen.Next()
str, err := gen.NextString()
```

位布局（共 64 位）：

```
| 41 位毫秒时间戳 | 10 位节点 ID | 12 位序列号 |
```

- 默认 epoch 为 `2020-01-01T00:00:00Z`，可在创建时用 `WithEpoch` 调整；
- 同一毫秒内序列号 0-4095，用尽后等待下一毫秒，不会回绕重复；
- 时钟回拨在 `WithRollbackTolerance`（默认 5ms）内会继续使用上次时间戳并递增序列，
  超出窗口返回 `ErrClockRollback`，避免生成重复 ID；
- 41 位时间戳耗尽返回 `ErrTimestampExhausted`；
- `Next` 并发安全且单调递增。

拆解 ID：

```go
parts, err := gen.Parse(id)
// parts.Timestamp / parts.NodeID / parts.Sequence
```

部署要求：

- 每个实例节点号唯一（配置中心、环境变量或 StatefulSet 序号）；
- 服务器启用 NTP/PTP 时钟同步；
- 不要用 Snowflake ID 做安全令牌，它可被预测。

## ULID

```go
id, err := idgen.NewULID()          // 当前时间
id, err = idgen.NewULIDAt(t)        // 指定时间

info, err := idgen.ParseULID(id)
// info.Timestamp / info.Random
```

ULID 为 48 位毫秒时间戳 + 80 位加密随机数，Crockford Base32 编码为 26 字符：

- 同一毫秒内按随机部分排序，跨毫秒按时间字典序排序；
- 大小写不敏感，兼容 Crockford 别名 `I/L -> 1`、`O -> 0`；
- 适合需要直接放在 URL、日志或前端展示，又希望时间有序的场景；
- 随机部分来自 `crypto/rand`，同一毫秒内碰撞概率可忽略。

## 随机短 ID

```go
code, err := idgen.RandomString(8, "23456789ABCDEFGHJKLMNPQRSTUVWXYZ")
```

- 使用 `crypto/rand` 均匀采样，不使用 `math/rand`；
- `length` 范围 1-1024；字符集会去重，至少需要 2 个不同字符；
- 默认字符集为大小写字母 + 数字；
- 用于邀请码/文件名时建议去掉易混淆字符，并配合唯一约束与过期时间。

## 选型建议

- 数据库单机自增足够时优先使用数据库序列，减少分布式复杂度；
- 需要趋势递增、数值主键 → Snowflake；
- 需要字符串、时间有序、可读性较好 → ULID；
- 需要不可猜测的短码 → `RandomString`，并保证足够长度与唯一约束；
- 所有方案都应在数据库层保留唯一约束作为最后防线。
