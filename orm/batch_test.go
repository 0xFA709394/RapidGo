package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/rapidgo/rapidgo/orm"
)

func TestRepoCreateBatchAndDeleteByIDs(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	first := &repoUser{Name: "first", Email: "first@example.com"}
	second := &repoUser{Name: "second", Email: "second@example.com"}
	if err := repo.CreateBatch(ctx, []*repoUser{first, second}); err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || second.ID == 0 {
		t.Fatal("batch create did not backfill IDs")
	}
	count, err := repo.Count(ctx)
	if err != nil || count != 2 {
		t.Fatalf("count after batch = %d, %v", count, err)
	}
	if err := repo.CreateBatch(ctx, []*repoUser{{Name: "rollback"}, nil}); err == nil {
		t.Fatal("expected invalid batch error")
	}
	count, _ = repo.Count(ctx)
	if count != 2 {
		t.Fatalf("failed batch was not rolled back, count = %d", count)
	}
	if err := repo.DeleteByIDs(ctx, []uint{first.ID, second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	count, _ = repo.Count(ctx)
	if count != 0 {
		t.Fatalf("count after batch delete = %d", count)
	}
}

func TestRepoDeleteByIDsRollsBackWhenMissing(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	user := &repoUser{Name: "keep"}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteByIDs(ctx, []uint{user.ID, 99999}); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("DeleteByIDs() error = %v", err)
	}
	if _, err := repo.GetByID(ctx, user.ID); err != nil {
		t.Fatalf("existing record was deleted on partial failure: %v", err)
	}
	if err := repo.DeleteByIDs(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
