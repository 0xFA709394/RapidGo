// Package orm 封装 GORM：多驱动接入（sqlite/mysql/postgres）、连接池、
// 启动时 Ping 与可选 AutoMigrate，实现 rapidgo.Component。
package orm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// DB GORM 数据库组件。内嵌 *gorm.DB，可直接作为业务层的查询入口。
type DB struct {
	*gorm.DB
	cfg    config.DB
	log    *slog.Logger
	models []any

	metrics     *metrics.Metrics
	queryLogger *slogLogger
	statsStop   chan struct{}
	statsWG     sync.WaitGroup
}

// Open 打开数据库连接。
func Open(cfg config.DB, log *slog.Logger) (*DB, error) {
	if log == nil {
		log = slog.Default()
	}
	if !cfg.Enabled {
		return nil, fmt.Errorf("orm: db disabled in config")
	}
	gl := newSlogLogger(logx.Component(log, "db"), cfg.SlowQueryThreshold)
	var g *gorm.DB
	var err error
	switch cfg.Driver {
	case "sqlite":
		// 确保本地文件目录存在。
		if dir := filepath.Dir(cfg.DSN); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o755)
		}
		g, err = gorm.Open(sqlite.Open(cfg.DSN), &gorm.Config{Logger: gl, TranslateError: true})
	case "mysql":
		g, err = gorm.Open(mysql.Open(cfg.DSN), &gorm.Config{Logger: gl, TranslateError: true})
	case "postgres":
		g, err = gorm.Open(postgres.Open(cfg.DSN), &gorm.Config{Logger: gl, TranslateError: true})
	default:
		return nil, fmt.Errorf("orm: unsupported driver %q (sqlite|mysql|postgres)", cfg.Driver)
	}
	if err != nil {
		return nil, fmt.Errorf("orm: open %s: %w", cfg.Driver, err)
	}
	if sqlDB, err := g.DB(); err == nil {
		if cfg.MaxOpenConns > 0 {
			sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
		}
		if cfg.MaxIdleConns > 0 {
			sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
		}
		if cfg.ConnMaxLifetime > 0 {
			sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
		}
		if cfg.ConnMaxIdleTime > 0 {
			sqlDB.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
		}
	}
	return &DB{DB: g, cfg: cfg, log: logx.Component(log, "db"), queryLogger: gl}, nil
}

// WithMetrics 绑定数据库连接池指标。
func (d *DB) WithMetrics(m *metrics.Metrics) *DB {
	d.metrics = m
	if d.queryLogger != nil {
		d.queryLogger.setMetrics(m)
	}
	return d
}

// AutoMigrate 登记模型，在组件 Start 时统一建表。
func (d *DB) AutoMigrate(models ...any) *DB {
	d.models = append(d.models, models...)
	return d
}

// Name 组件名。
func (d *DB) Name() string { return "db" }

// Start 连接探活；若登记了模型则自动建表。
func (d *DB) Start(ctx context.Context) error {
	sqlDB, err := d.DB.DB()
	if err != nil {
		return fmt.Errorf("orm: get sql db: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		return fmt.Errorf("orm: ping: %w", err)
	}
	if d.cfg.AutoMigrate && len(d.models) > 0 {
		if err := d.DB.WithContext(ctx).AutoMigrate(d.models...); err != nil {
			return fmt.Errorf("orm: auto migrate: %w", err)
		}
		d.log.Info("auto migrate done", "models", len(d.models))
	}
	if d.metrics != nil && d.statsStop == nil {
		stop := make(chan struct{})
		d.statsStop = stop
		d.statsWG.Add(1)
		go d.collectStats(stop)
	}
	d.log.Info("ready", "driver", d.cfg.Driver)
	return nil
}

func (d *DB) collectStats(stop <-chan struct{}) {
	defer d.statsWG.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	d.recordStats()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			d.recordStats()
		}
	}
}

// CollectMetrics 立即刷新一次连接池指标（供测试/手动采集）。
func (d *DB) CollectMetrics() {
	if d.metrics != nil {
		d.recordStats()
	}
}

func (d *DB) recordStats() {
	sqlDB, err := d.DB.DB()
	if err != nil {
		return
	}
	d.metrics.RecordDBStats(sqlDB.Stats())
}

// Stop 关闭连接池。
func (d *DB) Stop(ctx context.Context) error {
	if stop := d.statsStop; stop != nil {
		close(stop)
		d.statsStop = nil
		d.statsWG.Wait()
	}
	sqlDB, err := d.DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// Page 为查询附加分页条件；size 上限 100，page 从 1 开始。
// 排序由调用方自行追加。
func Page(q *gorm.DB, page, size int) *gorm.DB {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	return q.Offset((page - 1) * size).Limit(size)
}

// WithCtx 返回携带请求上下文的会话（取消/超时随请求传播）。
func (d *DB) WithCtx(ctx context.Context) *gorm.DB {
	return d.DB.WithContext(ctx)
}

// Tx 在事务中执行 fn；fn 返回 error 或 panic 时回滚，否则提交。
func (d *DB) Tx(ctx context.Context, fn func(tx *gorm.DB) error) error {
	return d.DB.WithContext(ctx).Transaction(fn)
}

// HealthCheck 连接探活（实现健康检查接口，供 /readyz 聚合）。
func (d *DB) HealthCheck(ctx context.Context) error {
	sqlDB, err := d.DB.DB()
	if err != nil {
		return err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return sqlDB.PingContext(pingCtx)
}
