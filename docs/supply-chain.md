# 供应链与依赖安全

## 自动扫描

仓库提供 [.github/workflows/security.yml](../.github/workflows/security.yml)：

- `govulncheck v1.10.0`：Go 官方漏洞数据库匹配，覆盖调用链；
- `gosec v2.22.0`：高严重度/高置信度静态安全问题；
- push、PR 与每周定时任务触发。

本地：

```bash
make vuln   # govulncheck
make sec    # gosec（高严重度/高置信度）
```

## 依赖更新

- [.github/dependabot.yml](../.github/dependabot.yml) 每周检查 Go modules 与 GitHub Actions；
- 升级前关注 `CHANGELOG` 与破坏性变更；
- 生产发布应固定 GitHub Actions 版本/commit SHA，不直接使用 `@master`；
- `go.sum` 必须提交，CI 使用 `-mod=readonly` 默认行为。

## SBOM 与制品

- `go version -m <binary>` 可查看嵌入的模块版本；
- 发布流水线可生成 SBOM（如 Syft/CycloneDX）并随制品保存；
- 记录构建的 Go 版本、commit、构建时间；
- 容器镜像使用最小基础镜像与非 root 用户。

## 依赖审查清单

- [ ] 新增依赖的许可证与维护状态
- [ ] 是否引入 cgo/系统库
- [ ] 是否可被替换为标准库或内部实现
- [ ] 是否有已知 CVE 与可用修复版本
- [ ] 是否扩大攻击面（网络、反序列化、模板、命令执行）
- [ ] 升级后运行 `go test ./...` 与 `go test -race ./...`

## 边界

- `govulncheck` 可能漏报间接调用/运行期动态行为；
- `gosec` 规则存在误报，高严重度结果仍需人工确认；
- 扫描不能替代威胁建模、代码评审与运行时防护。
