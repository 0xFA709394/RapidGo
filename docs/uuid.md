# 内置 UUID

`uuid` 是框架内置的 UUID 实现，替代业务代码对 `github.com/google/uuid` 的直接依赖。

支持：

- `New()` / `NewString()`：UUID v4（crypto/rand）
- `Parse` / `MustParse`：标准 8-4-4-4-12、无连字符、`urn:uuid:` 前缀
- `UUID.String` / `IsNil` / `Version`
- `NewMD5`：UUID v3（确定性）
- `MarshalText` / `UnmarshalText`
- `database/sql` 的 `Scan` / `Value`

```go
id := uuid.NewString()
parsed, err := uuid.Parse(id)
```

注意：

- `NewString` 使用 crypto/rand，失败时 panic（与标准库随机数语义一致）；
- 不包含 UUID v1/v6/v7、二进制排序/时间提取等高级 API；
- OpenTelemetry SDK 仍间接依赖 `github.com/google/uuid`，但框架业务代码已不再直接导入；
- 数据库列类型仍按项目选择 `uuid`/`char(36)`/`binary(16)` 并自行处理转换。
