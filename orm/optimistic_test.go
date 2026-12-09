package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

type versionedUser struct {
	ID      uint   `gorm:"primaryKey"`
	Name    string `gorm:"size:64"`
	Version uint64
}

func TestRepoUpdateVersion(t *testing.T) {
	db := newTestDB(t)
	if err := db.AutoMigrate(&versionedUser{}).Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer db.Stop(context.Background())
	repo := orm.NewRepo[versionedUser](db.DB)
	ctx := context.Background()
	user := &versionedUser{Name: "first"}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	patch := map[string]any{"name": "second", "version": uint64(99)}
	if err := repo.UpdateVersion(ctx, user.ID, 0, patch); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByID(ctx, user.ID)
	if err != nil || got.Name != "second" || got.Version != 1 {
		t.Fatalf("after first update = %#v, %v", got, err)
	}
	if patch["version"] != uint64(99) {
		t.Fatal("UpdateVersion mutated caller patch")
	}
	if err := repo.UpdateVersion(ctx, user.ID, 0, map[string]any{"name": "lost"}); !errors.Is(err, orm.ErrVersionConflict) {
		t.Fatalf("stale update error = %v", err)
	}
	if err := repo.UpdateVersion(ctx, user.ID, 1, map[string]any{"name": "third"}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetByID(ctx, user.ID)
	if got.Name != "third" || got.Version != 2 {
		t.Fatalf("after second update = %#v", got)
	}
	if err := repo.UpdateVersion(ctx, 99999, 0, map[string]any{"name": "missing"}); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("missing record error = %v", err)
	}
	if err := repo.UpdateVersion(ctx, user.ID, 2, nil); errorsx.From(err).Code != errorsx.CodeBadRequest {
		t.Fatalf("empty patch error = %v", err)
	}
}
