package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/rapidgo/rapidgo/orm"
)

func TestRepoRestoreSoftDeletedRecord(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	user := &repoUser{Name: "alice", Email: "a@example.com"}
	if err := repo.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, user.ID); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("deleted record GetByID() error = %v", err)
	}

	if err := repo.Restore(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByID(ctx, user.ID)
	if err != nil || got.Email != user.Email || got.DeletedAt.Valid {
		t.Fatalf("restored record = %#v, %v", got, err)
	}
	if err := repo.Restore(ctx, user.ID); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("repeated Restore() error = %v", err)
	}
	if err := repo.Restore(ctx, 99999); !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("missing Restore() error = %v", err)
	}
}
