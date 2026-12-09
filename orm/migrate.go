package orm

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
)

// Migration 是一个不可变的数据库版本变更。Version 必须为正数且在应用内唯一。
type Migration struct {
	Version uint64
	Name    string
	Up      func(ctx context.Context, tx *gorm.DB) error
	Down    func(ctx context.Context, tx *gorm.DB) error
}

// MigrationRecord 是已执行版本的持久化记录。
type MigrationRecord struct {
	Version   uint64    `gorm:"primaryKey"`
	Name      string    `gorm:"size:255;not null"`
	AppliedAt time.Time `gorm:"not null"`
}

// TableName 返回框架迁移记录表名。
func (MigrationRecord) TableName() string { return "rapidgo_schema_migrations" }

// MigrationStatus 描述一个已声明迁移的执行状态。
type MigrationStatus struct {
	Version   uint64
	Name      string
	Applied   bool
	AppliedAt *time.Time
}

// Migrator 按版本执行 Go 数据库迁移。
type Migrator struct {
	db *gorm.DB
}

// NewMigrator 创建版本化迁移器。
func NewMigrator(db *gorm.DB) (*Migrator, error) {
	if db == nil {
		return nil, errors.New("orm: nil migrator db")
	}
	return &Migrator{db: db}, nil
}

// Migrate 按 Version 升序执行未应用的迁移，返回本次执行数量。
// 每个 Up 与版本记录在同一事务中提交；已应用版本会跳过。
func (m *Migrator) Migrate(ctx context.Context, migrations ...Migration) (int, error) {
	ordered, err := validateMigrations(migrations)
	if err != nil {
		return 0, err
	}
	applied, err := m.prepare(ctx, ordered)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, migration := range ordered {
		if _, ok := applied[migration.Version]; ok {
			continue
		}
		if err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := migration.Up(ctx, tx); err != nil {
				return err
			}
			return tx.Create(&MigrationRecord{
				Version:   migration.Version,
				Name:      migration.Name,
				AppliedAt: time.Now().UTC(),
			}).Error
		}); err != nil {
			return count, fmt.Errorf("orm: migrate %d %s: %w", migration.Version, migration.Name, err)
		}
		count++
	}
	return count, nil
}

// Rollback 回退当前已应用的最高版本，返回是否执行了回退。
// 目标迁移必须声明 Down；Down 与删除版本记录在同一事务中执行。
func (m *Migrator) Rollback(ctx context.Context, migrations ...Migration) (bool, error) {
	ordered, err := validateMigrations(migrations)
	if err != nil {
		return false, err
	}
	applied, err := m.prepare(ctx, ordered)
	if err != nil {
		return false, err
	}
	for i := len(ordered) - 1; i >= 0; i-- {
		migration := ordered[i]
		if _, ok := applied[migration.Version]; !ok {
			continue
		}
		if migration.Down == nil {
			return false, fmt.Errorf("orm: rollback %d %s: down migration required", migration.Version, migration.Name)
		}
		if err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := migration.Down(ctx, tx); err != nil {
				return err
			}
			return tx.Where("version = ?", migration.Version).Delete(&MigrationRecord{}).Error
		}); err != nil {
			return false, fmt.Errorf("orm: rollback %d %s: %w", migration.Version, migration.Name, err)
		}
		return true, nil
	}
	return false, nil
}

// Status 返回所有已声明迁移的状态，按 Version 升序排列。
func (m *Migrator) Status(ctx context.Context, migrations ...Migration) ([]MigrationStatus, error) {
	ordered, err := validateMigrations(migrations)
	if err != nil {
		return nil, err
	}
	applied, err := m.prepare(ctx, ordered)
	if err != nil {
		return nil, err
	}
	statuses := make([]MigrationStatus, 0, len(ordered))
	for _, migration := range ordered {
		status := MigrationStatus{Version: migration.Version, Name: migration.Name}
		if record, ok := applied[migration.Version]; ok {
			status.Applied = true
			appliedAt := record.AppliedAt
			status.AppliedAt = &appliedAt
		}
		statuses = append(statuses, status)
	}
	return statuses, nil
}

func (m *Migrator) prepare(ctx context.Context, migrations []Migration) (map[uint64]MigrationRecord, error) {
	if err := m.db.WithContext(ctx).AutoMigrate(&MigrationRecord{}); err != nil {
		return nil, fmt.Errorf("orm: migrate schema version table: %w", err)
	}
	var records []MigrationRecord
	if err := m.db.WithContext(ctx).Find(&records).Error; err != nil {
		return nil, fmt.Errorf("orm: load schema versions: %w", err)
	}
	applied := make(map[uint64]MigrationRecord, len(records))
	for _, record := range records {
		applied[record.Version] = record
	}
	for _, migration := range migrations {
		if record, ok := applied[migration.Version]; ok && record.Name != migration.Name {
			return nil, fmt.Errorf("orm: migration %d name changed from %q to %q", migration.Version, record.Name, migration.Name)
		}
	}
	return applied, nil
}

func validateMigrations(migrations []Migration) ([]Migration, error) {
	ordered := append([]Migration(nil), migrations...)
	seen := make(map[uint64]struct{}, len(ordered))
	for i := range ordered {
		migration := &ordered[i]
		if migration.Version == 0 {
			return nil, errors.New("orm: migration version must be positive")
		}
		if migration.Up == nil {
			return nil, fmt.Errorf("orm: migration %d up function required", migration.Version)
		}
		if migration.Name == "" {
			migration.Name = fmt.Sprintf("migration_%d", migration.Version)
		}
		if _, ok := seen[migration.Version]; ok {
			return nil, fmt.Errorf("orm: duplicate migration version %d", migration.Version)
		}
		seen[migration.Version] = struct{}{}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Version < ordered[j].Version })
	return ordered, nil
}
