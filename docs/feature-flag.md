# 特性开关与灰度发布

`featureflag` 提供轻量级特性开关：全局启停、用户/租户白名单与黑名单、按用户或租户
稳定分流的百分比灰度，以及 YAML/JSON 配置热加载。评估结果带 `Reason`，便于日志、
指标与问题排查。

## 配置

```yaml
# configs/flags.yaml
flags:
  - key: new-checkout
    description: 新版结算流程
    enabled: true
    percentage: 20        # 20% 灰度
    bucket_by: user       # user（默认）或 tenant
    allow_users: [alice, bob]
    deny_users: [mallory]
    allow_tenants: [tenant-A]
    deny_tenants: [tenant-B]

  - key: maintenance
    description: 维护模式总开关
    enabled: false
```

加载：

```go
flags := featureflag.New()
if err := flags.LoadFile("configs/flags.yaml"); err != nil {
    log.Fatal(err)
}
```

支持 `flags:` 包装或裸数组，`.json` 文件同样可用。

## 评估

```go
res, err := flags.Evaluate(ctx, "new-checkout", featureflag.Target{
    UserID:   principal.UserID,
    TenantID: principal.TenantID,
})
if err != nil {
    // 未定义开关返回 featureflag.ErrNotFound
}
if res.Enabled {
    // 新逻辑
}
```

便捷判断：

```go
if flags.Enabled(ctx, "new-checkout", target) { ... }
```

### 评估优先级

1. 开关不存在 → `not_found`（`ErrNotFound`）
2. `enabled: false` → `disabled`（总开关优先，白名单也不会绕过）
3. 命中 `deny_users` / `deny_tenants` → `denied`（拒绝优先）
4. 命中 `allow_users` / `allow_tenants` → `allowed`
5. `percentage >= 100` → `percentage`（对所有主体开启）
6. `percentage <= 0` → `out_of_bucket`
7. 按 `bucket_by` 找到用户/租户，缺少主体 → `no_target`
8. 稳定哈希分桶 0-9999，小于 `percentage*100` → `percentage`，否则 `out_of_bucket`

分桶哈希为 `SHA256(flagKey + "\x00" + identifier)` 的前 8 字节，同一用户在同一开关上
结果稳定；不同开关之间相互独立。灰度比例调整会重新分桶，已进入/退出的用户可能变化，
这是百分比灰度的预期行为。

### 从 context 读取主体

```go
ctx = featureflag.WithTarget(ctx, featureflag.Target{
    UserID:   "u-1",
    TenantID: "tenant-A",
})
if flags.EnabledFor(ctx, "new-checkout") {
    // ...
}
```

适合在 JWT/API Key 中间件之后注入主体，业务代码只传 ctx。未注入时视为空主体：
百分比灰度返回 `no_target`，显式白名单仍可命中。

## 配置热加载

`FileSource` 实现 `Name/Start/Stop`，可直接注册到 App，按间隔检查文件 mtime/size：

```go
flags := featureflag.New()
source, err := featureflag.NewFileSource(flags, "configs/flags.yaml", 10*time.Second)
if err != nil {
    return err
}
app.Register(source)
```

- 启动时加载失败会阻止组件启动，避免带着空开关跑起来；
- 运行中文件非法时保留旧配置并记录 warning，下个周期继续重试；
- 新配置只有在完整解析并校验通过后才会原子替换；
- 多实例部署时，各实例读取同一份配置（如配置中心挂载文件）或调用 `Replace` 分发，
  每个实例的轮询间隔会造成短暂不一致，灰度比例变更需接受这一窗口。

手动更新：

```go
if err := flags.Replace([]featureflag.Flag{...}); err != nil {
    // 重复 key、非法百分比等会整体失败，现有配置不变
}
flags.Set(featureflag.Flag{Key: "beta", Enabled: true, Percentage: 100})
flags.Delete("legacy")
```

## 与 HTTP 处理器集成

```go
func (h *Handler) Checkout(c *httpx.Ctx) error {
    principal, _ := auth.PrincipalFrom(c.R.Context())
    target := featureflag.Target{UserID: principal.UserID, TenantID: principal.TenantID}
    if h.Flags.Enabled(c.R.Context(), "new-checkout", target) {
        return h.checkoutV2(c)
    }
    return h.checkoutV1(c)
}
```

## 设计约束

- 特性开关不是权限系统：不要用开关替代 RBAC/租户隔离，开关只控制功能路径。
- 未定义开关默认关闭；上线新功能前先加配置，再发代码，最后按需开启。
- 总开关 `enabled: false` 是紧急止血手段，优先于白名单。
- 开关 key 建议使用 `模块.功能` 形式（如 `checkout.v2`），最长 128 字节，不能含空白/控制字符。
- 配置文件属于可信输入；不要让用户请求直接修改开关配置。
