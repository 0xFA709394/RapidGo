# TLS 与 mTLS 证书轮换

框架的 HTTP/gRPC 服务在每次 TLS 握手时检查证书/私钥文件 mtime，变化后自动加载；
失败保留旧证书。客户端 CA（mTLS）同样按 mtime 热更新。

## 服务端证书

1. 新证书/私钥写入临时路径并校验：
   ```bash
   openssl x509 -in new.crt -noout -dates -subject
   openssl pkey -in new.key -noout
   ```
2. 原子替换为配置中的 `tls.cert_file` / `tls.key_file`（同一文件系统 rename）。
3. 观察：
   - `tls_certificate_expiry_timestamp_seconds` 更新
   - 新握手成功
   - 无 TLS 握手错误
4. 旧证书保留一个发布周期再删除。

注意：文件 mtime 必须变化；某些部署工具会保留 mtime，替换后 touch 或重启。

## 客户端 CA（mTLS）

适用：`http.tls.client_ca_file` / `grpc.tls.client_ca_file`，`require_client_cert: true`。

1. 生成新 CA 并签发客户端证书。
2. 将 **新 CA 追加** 到 `client_ca_file`（旧 CA + 新 CA），等待 mtime 热更新。
3. 分发新客户端证书；观察 `tls_client_ca_expiry_timestamp_seconds`。
4. 确认客户端全部切换后，移除旧 CA 并再次热更新。
5. 若轮换期间旧客户端仍连接，保留双 CA 窗口。

`tls_client_ca_expiry_timestamp_seconds` 取 CA 文件中最早过期证书；移除旧 CA 后该值会更新。

## 零停机顺序

```text
服务端证书：新证书落盘 → 观察指标/握手 → 保留旧文件 → 清理
mTLS CA：  旧+新 CA 并存 → 分发客户端 → 观察 → 移除旧 CA
```

## 回滚

- 服务端：恢复旧证书/私钥，mtime 变化后自动生效。
- mTLS：恢复旧 CA 文件；必要时临时关闭 `require_client_cert`（需评审）。
- 回滚后确认 `tls_*_expiry_timestamp_seconds` 与握手错误率。

## 告警

- 服务端证书：30 天 warning、7 天 page
- 客户端 CA：30 天 warning、7 天 page
- 握手错误率/HSTS 回归应纳入入口监控

## 边界

- CA 文件变更对已建立连接不生效，新连接生效。
- 某些平台不支持目录 fsync；证书文件仍应原子替换。
- 轮换脚本需避免写入半截证书：先写临时文件再 rename。
