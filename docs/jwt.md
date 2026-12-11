# 内置 JWT

`jwt` 是框架内部 JWT 实现，已替代 `github.com/golang-jwt/jwt/v5`，供 `auth`、
HTTP 中间件与 IM 鉴权共用。

支持：

- HS256 / HS384 / HS512
- `RegisteredClaims`（iss/sub/aud/exp/nbf/iat/jti）
- 自定义 Claims（实现 `Claims` 接口）
- `kid` Header 与多密钥验签
- issuer / audience / leeway 校验
- `NumericDate`、`ClaimStrings`（aud 单值或数组）

## 签发/解析

```go
claims := &auth.Claims{
    UserID: "user-1",
    RegisteredClaims: jwt.RegisteredClaims{
        Issuer:    "rapidgo",
        Subject:   "user-1",
        Audience:  jwt.ClaimStrings{"orders"},
        IssuedAt:  jwt.NewNumericDate(time.Now()),
        ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
    },
}
token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
```

```go
parsed := &auth.Claims{}
_, err := jwt.ParseWithClaims(token, parsed, func(t *jwt.Token) (any, error) {
    if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
        return nil, errors.New("unexpected signing method")
    }
    return []byte(secret), nil
}, jwt.WithIssuer("rapidgo"), jwt.WithAudience("orders"))
```

通常直接使用 `auth.SignToken` / `auth.ParseTokenWithOptions`，
或 HTTP 中间件 `middleware.JWT`，不需要直接操作 `jwt` 包。

## 迁移说明

- 导入路径：`github.com/golang-jwt/jwt/v5` → `github.com/rapidgo/rapidgo/jwt`
- 常用类型/函数名称保持一致：`Claims`、`RegisteredClaims`、`NumericDate`、
  `ClaimStrings`、`NewWithClaims`、`ParseWithClaims`、`SigningMethodHS256`、
  `WithIssuer`、`WithAudience`、`WithLeeway`
- 当前只实现 HMAC 系列；不包含 RSA/ECDSA/EdDSA、JWK/JWKS、JWE
- 业务自定义 Claims 需实现本包的 `Claims` 接口（通常嵌入 `RegisteredClaims` 即可）

## 安全建议

- HS 密钥至少 32 字节高熵随机值，按 kid 轮换并保留旧密钥到旧 Token 过期；
- 验签前检查 `t.Method`，禁止接受 `none` 或非预期算法；
- 始终校验 `exp`，跨服务使用 `iss`/`aud` 与合理 leeway；
- `jti` 可用于注销/重放控制，配合 `auth` 的 Redis 撤销列表；
- 不要把 JWT 当会话存储：权限变更需短 TTL、版本号或撤销机制；
- 不要在日志中打印完整 Token 或密钥。
