# 安全事件响应 Runbook

本 Runbook 面向已经使用 RapidGo 认证、会话、审计/安全事件、限流和 TLS 能力的生产服务。
它是操作起点，不替代组织的安全流程、法务与合规评审。

## 严重级别

| 级别 | 示例 | 目标响应 |
|---|---|---|
| SEV-1 | 签名密钥/数据库凭据泄漏、确认数据外泄、全站不可用 | 立即，15 分钟内拉群 |
| SEV-2 | 单个租户凭据泄漏、持续越权、Redis/Kafka 被入侵 | 1 小时内 |
| SEV-3 | 异常登录/限流激增、证书即将过期、审计归档失败 | 当日 |

## 通用第一步

1. **保留证据**：不要清空日志/审计/安全事件；记录时间线、请求 ID、用户/租户、源 IP。
2. **确认范围**：按 `request_id`、`user_id`、`tenant_id`、`reason` 查询安全事件。
3. **止损优先**：撤销会话/令牌、禁用 API Key、限流或下线入口，再修复根因。
4. **通知**：按合规要求通知安全、法务、客户；不要公开未确认细节。

## JWT 签名密钥泄漏

```go
// 1. 立即切换到新 keyring（旧密钥只保留验证窗口，不用于签发）
signer := auth.NewKeyringSigner(newKeyID, newSecret)
signer.Add(oldKeyID, oldSecret) // 验证旧 token，按窗口移除

// 2. 撤销全部存量 token（Redis 示例）
revoker, _ := auth.NewRedisTokenRevoker(redisClient, "")
// JTI 已登记时逐个 Revoke；或按用户/租户撤销会话
registry, _ := auth.NewSessionRegistry(redisClient, revoker, "")
_ = registry.RevokeAll(ctx, userID)
```

- 刷新令牌存储需同时撤销；
- API Key 认证器需轮换密钥；
- 确认旧 token 在最大 TTL 后失效，再移除旧验证密钥；
- 检查审计日志中异常签发/刷新。

## 用户账号被盗 / 密码泄漏

1. 强制密码重置，`PasswordNeedsRehash` 检查旧哈希成本；
2. 撤销该用户全部 refresh token 与 Access JTI；
3. 清理会话注册表；
4. 检查登录失败锁定、异常登录 IP、权限变更；
5. 如涉及 MFA/恢复码，撤销恢复码并重新生成。

## Redis 被入侵或异常

- 立即更换 `redis.password` 与 TLS 客户端证书；
- 检查 `redis.driver`、ACL、持久化文件、异常 key/Streams；
- 撤销依赖 Redis 的会话、限流、幂等键；
- 若缓存被投毒，清理受影响 key 并回源校验；
- 审计 `cache`、`auth`、`quota`、`mq` 相关日志；
- 启用 `redis.tls` 并限制网络访问。

## Kafka 被入侵或异常

- 轮换 SASL 凭据和 TLS 证书；
- 检查 topic ACL、消费组、异常生产/消费；
- 暂停可疑消费者，保留 pending 消息；
- 校验 Outbox 事件与业务状态一致性；
- 使用 `mq.kafka.tls`/`sasl`，禁止明文跨网。

## 证书轮换

详细步骤见 [tls-rotation.md](tls-rotation.md)。与泄漏

- HTTP/gRPC 服务端证书：覆盖 cert/key 文件，下一次握手自动加载；
- Redis/Kafka 客户端证书：新连接自动加载；CA 变更需重启；
- 吊销旧证书并确认新证书链、SAN、有效期；
- 监控 `TLS` 端点与握手错误。

## 过载/DDoS

```yaml
http:
  max_conns: 10000
  max_inflight_requests: 2000
  max_body_bytes: 8388608
```

- 优先启用 WAF/CDN/网关清洗；
- 对登录、验证码、支付等入口启用 Redis 分布式限流；
- 缩短超时、开启熔断/舱壁，保护数据库和下游；
- 观察 `security_events_total{reason="rate_limited"}` 与 503/429；
- 不要仅靠扩大连接数，避免雪崩。

## 数据外泄调查

1. 从 `securityevents` 按用户/租户/时间/路径导出 NDJSON 或 CSV；
2. 查询 `audit` 写操作记录，核对请求 ID 与操作者；
3. 校验归档 `.sha256`（`VerifyArchives`），固定证据；
4. 检查对象存储访问日志、数据库审计、下游调用；
5. 保留原始日志，不在原库上做破坏性清理。

## 审计/安全事件保留

- 审计：`audit.Maintenance` 自动归档，`VerifyArchives` 巡检；
- 安全事件：`securityevents.Maintenance` 自动归档；
- 生产保留周期由合规决定，归档对象设置生命周期与访问控制；
- 归档失败会保留源记录并输出 `archive_runs_total{result="error"}`。

## 事后

- 复盘根因、检测缺口、响应时间；
- 补充告警规则（[docs/alerting.md](alerting.md)）；
- 更新密钥/证书轮换自动化；
- 对修复项建立 owner、截止时间和验证证据。

## 相关文档

- [认证授权](auth.md)
- [安全事件](security-events.md)
- [审计](audit.md)
- [告警规则](alerting.md)
- [HTTP 服务加固](http-server.md)
- [gRPC 服务加固](grpc-server.md)
- [Redis](redisx.md)
- [MQ](mq.md)
