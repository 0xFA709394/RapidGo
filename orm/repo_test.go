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
	return newRepoFor[repoUser](t)
}

func newRepoFor[T any](t *testing.T) *orm.Repo[T] {
	t.Helper()
	db, err := orm.Open(config.DB{
		Enabled: true, Driver: "sqlite",
		DSN:         filepath.Join(t.TempDir(), "repo.db"),
		AutoMigrate: true,
	}, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(new(T)).Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Stop(context.Background()) })
	return orm.NewRepo[T](db.DB)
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
	if err := repo.Update(ctx, u.ID, map[string]any{"name": "alice2"}); err != nil {
		t.Fatalf("same-value update should succeed: %v", err)
	}
	if err := repo.Update(ctx, 99999, map[string]any{"name": "nobody"}); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("update missing record error = %v", err)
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

func TestRepoListCursor(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	for i := 0; i < 7; i++ {
		if err := repo.Create(ctx, &repoUser{Name: "u", Email: "e"}); err != nil {
			t.Fatal(err)
		}
	}

	first, err := repo.ListCursor(ctx, "", 3)
	if err != nil || len(first.List) != 3 || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("first cursor page = %#v, %v", first, err)
	}
	if first.List[0].ID != 7 || first.List[2].ID != 5 {
		t.Fatalf("first page IDs = %#v", first.List)
	}
	second, err := repo.ListCursor(ctx, first.NextCursor, 3)
	if err != nil || len(second.List) != 3 || !second.HasMore {
		t.Fatalf("second cursor page = %#v, %v", second, err)
	}
	if second.List[0].ID != 4 || second.List[2].ID != 2 || second.List[0].ID >= first.List[2].ID {
		t.Fatalf("second page IDs = %#v", second.List)
	}
	third, err := repo.ListCursor(ctx, second.NextCursor, 3)
	if err != nil || len(third.List) != 1 || third.HasMore || third.NextCursor != "" || third.List[0].ID != 1 {
		t.Fatalf("third cursor page = %#v, %v", third, err)
	}

	exact, err := repo.ListCursor(ctx, "", 7)
	if err != nil || len(exact.List) != 7 || exact.HasMore || exact.NextCursor != "" {
		t.Fatalf("exact cursor page = %#v, %v", exact, err)
	}
	filtered, err := repo.ListCursor(ctx, "", 10, func(q *gorm.DB) *gorm.DB {
		return q.Where("name = ?", "nobody")
	})
	if err != nil || len(filtered.List) != 0 || filtered.HasMore || filtered.List == nil {
		t.Fatalf("filtered cursor page = %#v, %v", filtered, err)
	}
}

func TestRepoListCursorRejectsInvalidCursor(t *testing.T) {
	repo := newRepo(t)
	for _, cursor := range []string{"plain", "v1.@@", "v1.MA", "v1.YWJj"} {
		_, err := repo.ListCursor(context.Background(), cursor, 20)
		if errorsx.From(err).Code != errorsx.CodeValidation {
			t.Fatalf("cursor %q error = %v", cursor, err)
		}
	}
}
