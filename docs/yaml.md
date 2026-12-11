# 内置 YAML 解析

`internal/yaml` 内化了 `gopkg.in/yaml.v3`，业务代码不再直接依赖该模块。

来源与许可：

- 代码来自 `gopkg.in/yaml.v3 v3.0.1`；
- 保留原 `LICENSE` / `NOTICE`（MIT + Apache-2.0）；
- 仅改变包位置，API 与解析行为保持一致。

支持：

- YAML 1.2 常用语法：映射、序列、锚点/别名、合并键、块标量、流式集合；
- `Unmarshal` 到 struct/map/slice，支持 `yaml:"..."` 标签；
- `time.Duration` 字符串（如 `3s`、`250ms`）；
- 多文档、Node API、Marshal/Encoder 等原库能力。

使用：

```go
if err := yaml.Unmarshal(data, cfg); err != nil {
    return err
}
```

`config`、`featureflag`、`i18n` 已切换到内置实现。由于是完整内化，已有 YAML 配置无需改写；
新增解析能力仍应按 YAML 1.2 语义测试。
