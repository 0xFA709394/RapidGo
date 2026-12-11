# 敏感字段加密（AES-256-GCM）

`cryptox` 提供 AES-256-GCM 认证加密与可轮换密钥环，适合手机号、身份证、地址、
支付信息等敏感字段落库前加密。密文带版本与 key ID，支持平滑轮换密钥。

## 生成与加载密钥

```bash
# 生成 32 字节密钥并 base64 输出
openssl rand -base64 32
```

```go
key, err := cryptox.KeyFromBase64(os.Getenv("DATA_ENCRYPTION_KEY"))
cipher, err := cryptox.NewCipher(key)

token, err := cipher.EncryptString("13800138000")
plain, err := cipher.DecryptString(token)
```

也支持 `GenerateKey()`、`KeyFromHex()`。密钥必须为 32 字节；建议通过环境变量或
密钥管理服务注入，不要写入代码或仓库。

## 单密钥 vs 密钥环

单密钥 `Cipher` 简单，密文格式为：

```
v1:<base64url(nonce || ciphertext+tag)>
```

需要轮换时使用 `Keyring`，密文携带 key ID：

```
v1:<key-id>:<base64url(nonce || ciphertext+tag)>
```

```go
ring, err := cryptox.NewKeyringFromBase64("2026-01", map[string]string{
    "2025-01": os.Getenv("DATA_KEY_2025"),
    "2026-01": os.Getenv("DATA_KEY_2026"),
})
```

- 新数据始终使用 `PrimaryID` 对应密钥加密；
- 旧密文按 token 中的 key ID 自动选择密钥解密；
- 轮换：`AddKey(newID, newKey, true)` 后新数据使用新密钥，旧数据仍可读；
- 旧数据全部重加密后可 `RemoveKey(oldID)`；不能删除当前 primary；
- `SetPrimary` 可回切，`KeyIDs` 用于审计。

## AAD 绑定上下文

GCM 支持附加认证数据（AAD）：AAD 不写入密文，但解密时必须一致。建议把字段名、
租户/用户 ID 作为 AAD，防止密文在字段或租户之间被搬移：

```go
token, err := ring.EncryptWithAAD([]byte(phone), []byte("users.phone:"+userID))
phone, err := ring.DecryptWithAAD(user.PhoneCipher, []byte("users.phone:"+userID))
```

AAD 不匹配、密钥错误或密文被篡改都会返回 `cryptox.ErrDecrypt`；token 格式错误返回
`ErrInvalidToken`，未知 key ID 返回 `ErrUnknownKey`。

## JSON 字段

```go
type Profile struct {
    Phone string `json:"phone"`
    IDCard string `json:"id_card"`
}

token, err := ring.EncryptJSON(profile)
var out Profile
err = ring.DecryptJSON(token, &out)
```

## 落库建议

```go
type User struct {
    ID          int64
    PhoneCipher string `gorm:"column:phone_cipher;size:1024"`
}

// 写入
token, err := ring.EncryptString(req.Phone)
user.PhoneCipher = token

// 读取
phone, err := ring.DecryptString(user.PhoneCipher)
```

- 密文比明文长（nonce 12 字节 + GCM tag 16 字节 + base64 膨胀），列宽至少按
  明文上限 × 1.5 + 64 预留；
- 需要按手机号精确查询时，额外存 HMAC-SHA256 摘要列并建索引，不要用密文查询；
- 加密不等于脱敏：日志、导出、缓存仍需按敏感数据处理；
- 密码不要用本包加密，使用 bcrypt/Argon2 单向哈希；
- 密钥轮换期间保留旧 key，确认无旧密文后再删除。

## 安全边界

- AES-256-GCM 提供机密性与完整性，nonce 使用 crypto/rand 随机生成；
- 密钥泄露等同于数据泄露，必须配合 KMS/HSM、最小权限与访问审计；
- 进程内存中的明文与密钥仍是攻击面，敏感操作应限制日志与 dump；
- 本包不负责密钥托管、访问控制或字段级权限，需与应用权限模型配合。
