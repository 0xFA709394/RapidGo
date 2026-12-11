# 生产上线检查清单

按服务实际情况勾选；每项都对应框架内置能力或文档。

## 配置与密钥

- [ ] 上线前运行 `rapidgo doctor --format json` 且无 ERROR
- [ ] `make verify` 通过（build/vet/test/race/demo）

- [ ] `app.env: prod`，`app.name` 稳定且用于指标/日志
- [ ] 所有密钥通过环境变量/密钥管理注入，不写入仓库
- [ ] `jwt.secret` 足够随机，生产环境已强制配置
- [ ] 数据库/Redis/Kafka 密码不在 YAML 中明文保存
- [ ] 嵌套配置使用 `RAPIDGO_<段>_<子段>_<字段>`（如 `RAPIDGO_HTTP_TLS_CERT_FILE`）

## 网络与 TLS

- [ ] HTTP 启用 TLS 1.2+，证书/私钥可热更新
- [ ] 需要强身份时启用 mTLS（`client_ca_file` + `require_client_cert`）
- [ ] 证书过期告警已接入（30 天 warning / 7 天 page）
- [ ] `read_header_timeout`、`max_header_bytes`、`max_body_bytes` 已设置
- [ ] `max_inflight_requests` / `max_conns` 与容量匹配
- [ ] HSTS/CSP 等安全头按业务启用
- [ ] CORS 白名单明确，不依赖宽松默认

## 身份与访问

- [ ] JWT issuer/audience/expiry 合理，密钥可轮换
- [ ] Access 短期、Refresh 一次性轮换并启用复用检测
- [ ] 登录失败锁定、TOTP、密码策略、密码历史已启用
- [ ] TOTP 使用 `TOTPGuard` 防重放
- [ ] 登出/改密会撤销会话
- [ ] API Key 有最小权限与过期时间

## 限流与滥用

- [ ] 登录/注册/短信/上传等敏感接口有限流
- [ ] 多实例使用 `RedisRateLimit`，故障策略（fail-open/closed）已评审
- [ ] 限流拒绝指标与告警已接入
- [ ] 代理场景正确配置 `access_log_trust_proxy`

## 数据与依赖

- [ ] DB 连接池、超时、慢查询阈值已设置
- [ ] 唯一键/外键错误通过 `errors.Is(gorm.ErrDuplicatedKey)` 映射
- [ ] Redis 连接池、TLS、慢日志限流已配置
- [ ] Kafka TLS/SASL（PLAIN + TLS）已配置
- [ ] Outbox 启用，租约/续租/积压告警已接入
- [ ] MQ 死信 topic 与积压健康检查已配置

## 上传与存储

- [ ] 上传大小、MIME/扩展名白名单、SHA-256 校验启用
- [ ] 扫描器 hook 接入（如 ClamAV）
- [ ] 分片会话 TTL 与 janitor 启用
- [ ] 本地存储目录 fsync/权限正确，或使用 S3 分片上传
- [ ] 对象生命周期/归档策略明确

## 可观测性

- [ ] `/metrics` 仅内网或受保护
- [ ] `/healthz`、`/readyz` 接入 LB/K8s
- [ ] HTTP/gRPC/DB/Redis/MQ/Outbox/Worker/Cron 指标已采集
- [ ] 安全事件、审计、登录/刷新/TOTP/密码事件已接入
- [ ] 日志脱敏，敏感字段不入日志
- [ ] 告警规则按 SLO 调整，page 只覆盖用户可感知故障
- [ ] Dashboard 与告警使用同一 metrics namespace

## 运维与演练

- [ ] 优雅停机 `drain_delay`/`shutdown_timeout` 与发布流程匹配
- [ ] 备份与恢复演练通过（DB、对象存储）
- [ ] 密钥/证书轮换演练通过
- [ ] 安全事件响应 Runbook 已评审
- [ ] 容量压测与限流阈值验证
- [ ] 故障注入：Redis/Kafka/DB 不可用时的行为符合预期
