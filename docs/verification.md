# 验证与质量门禁

本仓库的本地/CI 门禁：

```bash
make verify
```

包含：

1. `go build -o bin/rapidgo ./cmd/rapidgo`
2. `go vet ./...`
3. `go test ./... -count=1`
4. `go test ./... -race -count=1`
5. `cd demo && go build ./...`

> 沙箱/无默认缓存环境可加 `GOCACHE=/tmp/rapidgo-gocache`。

## 额外覆盖

- `go test ./internal/scaffold`：
  - 生成项目 `go mod tidy` + `go build`
  - 启动生成服务并检查 `/healthz`
  - HTTPS TLS 启动
  - mTLS 强制客户端证书
  - 生成配置通过 `config.Load` 与 `doctor` error 级检查
- `go test ./deploy`：告警规则与 Grafana dashboard 结构
- `go test ./internal/docs`：README/docs 链接与锚点
- `go test ./metrics`：暴露格式、命名、并发与基准
- `go test ./auth`：登录/刷新/TOTP/密码历史
- `go test ./im`：跨节点消息与 presence

## 最近一次结果

`make verify` 全部通过（build/vet/test/race/demo）。最终提交以 `git log -1` 为准。

## 发布前

- `rapidgo doctor --format json` 无 ERROR
- 生产检查清单逐项确认
- 备份/恢复、证书轮换、故障注入演练
