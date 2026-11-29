package orm_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/orm"
)

// gormDB 别名便于书写条件函数签名。
type gormDB = gorm.DB

type repoUser struct {
	ID    uint   `gorm:"primaryKey"`
	Name  string `gorm:"size:64"`
	Email string `gorm:"size:128;index"`
	orm.Timestamps
}

func newRepo(t *testing.T) *orm.Repo[repoUser] {
	t.Helper()
	db, err := orm.Open(config.DB{
		Enabled: true, Driver: "sqlite",
		DSN:         filepath.Join(t.TempDir(), "repo.db"),
		AutoMigrate: true,
	}, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&repoUser{}).Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Stop(context.Background()) })
	return orm.NewRepo[repoUser](db.DB)
}

func TestRepoCRUD(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()

	u := &repoUser{Name: "alice", Email: "a@x.com"}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 {
		t.Fatal("id not backfilled")
	}

	got, err := repo.GetByID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "alice" || got.CreatedAt.IsZero() {
		t.Fatalf("unexpected: %+v", got)
	}

	if err := repo.Update(ctx, u.ID, map[string]any{"name": "alice2"}); err != nil {
		t.Fatal(err)
	}
	got2, _ := repo.GetByID(ctx, u.ID)
	if got2.Name != "alice2" {
		t.Fatalf("update failed: %+v", got2)
	}

	// 未找到语义
	if _, err := repo.GetByID(ctx, 99999); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	var bizErr *errorsx.Error
	if _, err := repo.GetByID(ctx, 99999); !errors.As(err, &bizErr) || bizErr.Code != errorsx.CodeNotFound {
		t.Fatalf("should carry business code 40400: %v", err)
	}
	if bizErr.HTTPStatus() != 404 {
		t.Fatalf("should map to HTTP 404: %d", bizErr.HTTPStatus())
	}

	if err := repo.Delete(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, u.ID); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if err := repo.Delete(ctx, u.ID); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("delete twice should be ErrNotFound: %v", err)
	}
}

func TestRepoListPaging(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()

	for i := 0; i < 7; i++ {
		_ = repo.Create(ctx, &repoUser{Name: "u", Email: "e"})
	}
	list, total, err := repo.List(ctx, 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if total != 7 || len(list) != 3 {
		t.Fatalf("page1: total=%d len=%d", total, len(list))
	}
	// 默认按 id 倒序
	if list[0].ID <= list[1].ID {
		t.Fatal("expected id DESC order")
	}

	list2, _, err := repo.List(ctx, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != 1 {
		t.Fatalf("page3 should have 1 item, got %d", len(list2))
	}

	// 条件查询
	filtered, total2, err := repo.List(ctx, 1, 10, func(q *gorm.DB) *gorm.DB {
		return q.Where("name = ?", "nobody")
	})
	if err != nil {
		t.Fatal(err)
	}
	if total2 != 0 || len(filtered) != 0 {
		t.Fatalf("filter failed: %d %d", total2, len(filtered))
	}
}

func TestRepoCount(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	_ = repo.Create(ctx, &repoUser{Name: "x", Email: "same@x"})
	_ = repo.Create(ctx, &repoUser{Name: "y", Email: "same@x"})
	n, err := repo.Count(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Where("email = ?", "same@x")
	})
	if err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
}
