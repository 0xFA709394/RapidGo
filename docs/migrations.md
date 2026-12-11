# 版本化数据库迁移

`orm.Migrator` 用于管理长期演进的数据库结构。相比 AutoMigrate，它提供明确的版本
顺序、执行记录和回退入口，适合生产环境及需要审核的数据库变更。

## 使用 CLI 生成

```bash
rapidgo gen migration add_users
rapidgo gen migration add_order_status --version 20261209103000
```

默认使用 UTC 毫秒时间戳作为 Version，也可用 --version 显式指定。命令在
`internal/database/` 生成独立的 `<version>_<name>.go`，首次同时创建 `migrations.go`
集中注册和 Migrate/Rollback 助手；后续生成不会覆盖已有文件，重复版本会拒绝。
生成器会同时创建 `cmd/migrate/main.go` 和 registry 的 Status 助手，可直接执行完整流程：

```bash
go run ./cmd/migrate -action=up      # 执行全部未应用迁移
go run ./cmd/migrate -action=status  # 输出各版本执行状态
go run ./cmd/migrate -action=down    # 回退当前最高已应用版本
```

默认读取 `configs/config.yaml`，可用 `-config` 指定其他配置。已有入口不会被覆盖。
也可以在应用启动流程中直接调用 `database.Migrate(ctx, db.DB)`。

## 声明迁移

也可以手写迁移，使用递增数字或日期序号：

```go
var migrations = []orm.Migration{
    {
        Version: 20261209001,
        Name:    "create_users",
        Up: func(ctx context.Context, tx *gorm.DB) error {
            return tx.WithContext(ctx).Migrator().CreateTable(&model.User{})
        },
        Down: func(ctx context.Context, tx *gorm.DB) error {
            return tx.WithContext(ctx).Migrator().DropTable(&model.User{})
        },
    },
    {
        Version: 20261209002,
        Name:    "add_user_status",
        Up: func(ctx context.Context, tx *gorm.DB) error {
            return tx.WithContext(ctx).Migrator().AddColumn(&model.User{}, "Status")
        },
        Down: func(ctx context.Context, tx *gorm.DB) error {
            return tx.WithContext(ctx).Migrator().DropColumn(&model.User{}, "Status")
        },
    },
}
```

Version 必须为正数且唯一，Up 必填，Down 仅在需要回退时必填。输入顺序不重要，
Migrator 始终按 Version 升序执行。已执行迁移应视为不可变：不要修改旧版本的 Up，
而是新增更高版本。框架会检测同 Version 的 Name 是否被修改，但 Go 函数无法做内容校验。

## 启动前执行

```go
migrator, err := orm.NewMigrator(db.DB)
if err != nil {
    return err
}
applied, err := migrator.Migrate(ctx, migrations...)
if err != nil {
    return err
}
log.Info("database migrated", "applied", applied)
```

Migrate 自动创建 `rapidgo_schema_migrations` 表，跳过已执行版本，返回本次实际执行
数量。每个 Up 和对应版本记录在同一 GORM 事务中；Up 返回错误时当前迁移和版本记录
回滚，之前成功的版本保留。重复调用不会重复执行。

生产和预发布建议只启动一个迁移执行者，例如独立 Job 或发布步骤；当前 Migrator
不提供跨实例迁移锁，不应让多个实例同时执行同一批 DDL。开发和小型项目仍可保留
AutoMigrate，但不要让 AutoMigrate 与版本迁移同时修改同一批模型。

## 状态与回退

```go
statuses, err := migrator.Status(ctx, migrations...)
for _, status := range statuses {
    log.Info("migration", "version", status.Version, "name", status.Name,
        "applied", status.Applied, "applied_at", status.AppliedAt)
}

rolledBack, err := migrator.Rollback(ctx, migrations...)
```

Rollback 每次只回退当前已应用的最高版本，Down 与删除版本记录在同一事务中。
没有已应用版本时返回 `false, nil`；目标版本缺少 Down 时返回错误且保留记录。
不可逆迁移可以不提供 Down，但生产回滚方案需要另行设计。

## 数据库 DDL 注意事项

SQLite、PostgreSQL 对多数事务性 DDL 可以随 Up 错误回滚。MySQL 的 CREATE、ALTER
等 DDL 会隐式提交，无法保证“失败即完整撤销”；即使框架事务返回错误，也可能留下
部分 DDL。执行前应备份并在预发布验证，失败恢复需要依据具体 SQL 制定补偿方案。

复杂迁移可分多条 SQL 执行，业务数据回填应使用批量和合适的事务边界。涉及大表
变更、在线 DDL 或长时间锁表时，应使用数据库原生工具和独立发布流程。

## SQL 文件迁移

除 Go 函数外，可直接加载 `.up.sql` / `.down.sql` 文件，适合 DBA 审核 SQL 的团队：

```go
import "embed"

//go:embed migrations/*.sql
var migrationFS embed.FS

migrations, err := orm.LoadMigrationsFS(migrationFS, "migrations")
if err != nil {
    return err
}
applied, err := migrator.Migrate(ctx, migrations...)
```

文件命名：

```text
migrations/
  0001_create_users.up.sql
  0001_create_users.down.sql   # 可选
  0002_add_orders.up.sql
  0002_add_orders.down.sql
```

- 版本号必须为正整数，可带前导零；同一版本重复会报错；
- Up 文件必填，Down 可选；有 Down 无对应 Up 会报错；
- 文件名中的名称会作为 `Migration.Name`，已应用的版本不要改 Name；
- 非 `.up.sql` / `.down.sql` 文件会被忽略（README 等）；
- 本地目录可用 `orm.LoadMigrationsDir("migrations")`。

SQL 文件支持多语句，按分号拆分，并正确处理：

- 单引号、双引号、反引号字符串中的分号与转义；
- `--`、`#` 行注释和 `/* ... */` 块注释；
- PostgreSQL `$$` / `$tag$` dollar-quoted 函数体。

每个迁移仍由 `Migrator` 包在事务中执行，并写入版本记录。注意：

- 拆分器不解析 MySQL 存储过程的 `BEGIN ... END` 块，过程体内的分号会被拆开；
  这类迁移请使用 Go `Migration`，或把过程作为单条语句并通过其他方式执行；
- MySQL 的 DDL 隐式提交等限制仍然存在，见上文；
- 注释会被移除，MySQL 版本注释 `/*! ... */` / optimizer hint 不应依赖；
- 文件内容不会被校验和锁定；生产应在发布流程中审核并确保迁移文件不可变。

也可以用 `orm.SQLMigration(version, name, upSQL, downSQL)` 在 Go 中直接构造 SQL 迁移。
