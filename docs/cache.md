# Redis Cache-Aside 与回源合并

`cache.GetOrLoad` 是泛型 JSON 缓存助手，覆盖“先读缓存，miss 后查数据库并回填”的
常见模式，避免每个业务仓储重复实现序列化和并发回源逻辑。

## 基本用法

```go
func (r *UserRepo) GetByID(ctx context.Context, id uint) (User, error) {
    key := fmt.Sprintf("user:%d", id)
    return cache.GetOrLoad(ctx, r.cache, key, 10*time.Minute,
        func(ctx context.Context) (User, error) {
            var user User
            if err := r.db.WithContext(ctx).First(&user, id).Error; err != nil {
                return User{}, err
            }
            return user, nil
        })
}
```

首次调用从 loader 获取结果并以 JSON 写入 Redis，后续调用直接命中缓存。`ttl <= 0`
沿用 `JSONSet` 语义，表示不过期。更新或删除业务数据后应主动删除对应缓存：

```go
if err := db.WithContext(ctx).Save(&user).Error; err != nil {
    return err
}
return cacheClient.Del(ctx, fmt.Sprintf("user:%d", user.ID))
```

## TTL 抖动

批量加载、定时预热或大量 key 使用相同 TTL 时，缓存可能同时失效并形成回源洪峰。
`GetOrLoadWithOptions` 可在基础 TTL 上增加随机抖动，实际过期时间位于
`[TTL, TTL+Jitter]`，其余缓存、回源合并和错误语义与原 API 一致：

```go
user, err := cache.GetOrLoadWithOptions(ctx, cacheClient, key,
    cache.LoadOptions{TTL: 10 * time.Minute, Jitter: 2 * time.Minute},
    func(ctx context.Context) (*User, error) {
        return r.findUser(ctx, id)
    })
```

`TTL<=0` 仍表示不过期，此时不会应用抖动。负数 Jitter 以及 TTL 与 Jitter 相加溢出
会在回源前返回错误。抖动只用于分散过期时间，不能替代缓存回源合并或下游限流。

## 并发与错误语义

- 同一 `cache.Client` 内，相同 key 和结果类型的并发 miss 只执行一次 loader。
- 等待者可使用自己的 Context 独立取消，不会取消正在执行回源的首个调用方。
- loader 返回错误时不写缓存，错误原样返回，后续调用可以立即重试。
- loader panic 时会清理并发状态并唤醒等待者，然后向原调用方重新抛出 panic。
- Redis 读取失败时不绕过缓存直接回源，避免缓存故障瞬间打垮数据库。
- 数据加载成功但 Redis 回填失败时，同时返回已加载值和错误；调用方应按自身一致性
  要求决定是否使用该值。

回源合并是**进程内**能力。多个应用实例同时 miss 时仍可能各自回源；热点key的
跨实例重建可结合 `cache.RedisLocker`，但要避免在持锁等待期间阻塞普通读请求。

## 空结果缓存

指针类型的 `nil, nil` 会以 JSON `null` 缓存，可用于缓存“记录不存在”，防止短时间
内反复查询同一个不存在的 ID：

```go
user, err := cache.GetOrLoad(ctx, cacheClient, key, time.Minute,
    func(ctx context.Context) (*User, error) {
        var user User
        err := r.db.WithContext(ctx).First(&user, id).Error
        if errors.Is(err, gorm.ErrRecordNotFound) {
            return nil, nil
        }
        if err != nil {
            return nil, err
        }
        return &user, nil
    })
```

真实业务异常应返回 error，不要转换成 `nil, nil`，否则异常会被当作有效空结果缓存。
空结果应使用较短 TTL，并在创建记录后及时删除对应 key。

## Redis 分布式锁

`RedisLocker` 使用 SET NX + TTL 获取锁，并通过 Lua 校验随机 token 后释放，避免误删
其他实例的锁：

```go
locker := &cache.RedisLocker{Client: redisClient}
release, ok, err := locker.Acquire(ctx, "nightly-cleanup", 30*time.Second)
if err != nil {
    return err
}
if !ok {
    return nil // 其他实例正在执行。
}
defer release()
```

空锁名和非正 TTL 会返回错误，避免永不过期配置；Redis 租约 TTL 最小为 1ms。TTL 是
宕机后的自动释放上限。`cronx` 使用 RedisLocker 时会在任务期间自动续约；其他长任务可
使用 `AcquireLease` 获取租约，并定期调用 `lease.Renew(ctx, ttl)`。续约通过 Lua 校验私有
token 后执行 PEXPIRE，锁已丢失时返回 `ErrLockNotHeld`，此时必须停止工作，不能继续写
共享资源。只使用固定 TTL 时仍应确保其大于正常任务耗时。

释放通过 sync.Once 保证并发调用只解锁一次，并使用独立 3 秒 Context，即使业务 Context
已取消也会尝试释放。分布式锁不是强一致事务，忽略续约失败或 Context 取消的任务仍可能
在锁丢失后继续执行，关键资源更新必须再配合数据库唯一约束、乐观锁或条件更新。
