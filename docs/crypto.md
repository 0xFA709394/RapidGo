# 内置密码学组件

框架将原先直接依赖的 `golang.org/x/crypto` 中所需部分内化，业务代码不再直接导入
x/crypto。

## bcrypt / Blowfish

`internal/bcrypt` 与 `internal/blowfish` 来自 Go 官方 `golang.org/x/crypto`
（BSD-3-Clause），保留原版权声明与 LICENSE，仅调整内部 import 路径。

`auth.HashPassword`、`ComparePassword`、`PasswordNeedsRehash` 使用内置 bcrypt，
哈希格式与 `$2a$/$2b$` 标准 bcrypt 兼容，已有密码哈希无需迁移。

## HKDF

`internal/hkdf` 实现 RFC 5869 的 `Extract` / `Expand`，供 Web Push
（RFC 8291）派生 IKM/CEK/nonce 使用，并通过 RFC 5869 测试向量验证。

## 边界

- 未内化 x/crypto 的其它算法（ChaCha20、Ed25519、Argon2 等）；业务如需请显式引入；
- bcrypt 仍受 72 字节密码上限约束；
- 密码哈希参数变更应通过 `PasswordNeedsRehash` 渐进升级，不要一次性重算全部用户；
- 这些是实现级内化，不改变既有哈希/密文格式。
