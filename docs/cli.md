# 内置 CLI

`cmd/rapidgo` 使用框架内置命令树（`internal/cli.Command`），不再依赖 Cobra/pflag。

## 命令

```bash
rapidgo new <项目名> [--module=...] [--framework=...]
rapidgo gen crud <实体名> --fields "name:string,age:int" [--table=...] [--module=...] [--framework=...]
rapidgo gen module <模块名>
rapidgo gen migration <名称> [--version=...]
rapidgo gen proto <file.proto>
rapidgo run
rapidgo version
```

## 内置命令框架

- 命令/子命令树：`AddCommand`
- 长选项：`--name value` / `--name=value`，可与位置参数混排
- 必填选项：`MarkFlagRequired`
- 位置参数数量校验：`ExactArgs(n)`
- `RunE` / `Run`，`SetArgs` / `Execute`
- `--help` / `-h` 帮助
- `--` 停止解析，后续全部作为位置参数

示例：

```go
cmd := &cli.Command{Use: "greet <name>", Args: cli.ExactArgs(1),
    RunE: func(cmd *cli.Command, args []string) error {
        fmt.Println("hello", args[0])
        return nil
    },
}
var count uint64
cmd.Flags().Uint64Var(&count, "count", 1, "次数")
```

## 限制

- 只实现长选项，不支持 `-n` 短选项、选项缩写、持久化/全局选项；
- 不包含 Cobra 的自动补全、Man 页、shell completion、Viper 配置绑定；
- 帮助输出为简洁文本；
- 复杂 CLI 仍可在业务项目中使用 Cobra；框架脚手架只依赖标准库与内部命令框架；
- `rapidgo new` 生成的 `configs/config.yaml` 会通过框架 `config.Load` 校验，
  并在注入 JWT 密钥后通过 `doctor` 的 error 级检查；
- `rapidgo doctor --config configs/config.yaml [--format json]` 检查生产风险（TLS/insecure skip、JWT 强度/TTL、CORS、DB/Redis、迁移、MQ、本地驱动、明文凭据、指标命名空间、Cron 时区、监听地址、gRPC reflection、静态目录、并发/连接上限、日志/访问日志、trust_proxy、请求头/体上限、静态缓存头注入、HTTP 超时/停机）；
- CI 中会执行 `go mod tidy` + `go build ./...` 验证生成工程可编译（`-short` 可跳过）；
- CI 还会启动生成的服务并轮询 `/healthz`，验证默认配置可运行；
- 使用 openssl 自签证书时还会验证 HTTPS TLS 启动与 healthz；
- 生成 mTLS 配置时会验证无客户端证书被拒绝、有证书可访问。
