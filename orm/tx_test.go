package orm_test

import (
	"context"
	"errors"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

func TestRepoTxCommitsAllChanges(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	err := repo.Tx(ctx, func(tx *orm.Repo[repoUser]) error {
		if err := tx.Create(ctx, &repoUser{Name: "alice", Email: "a@example.com"}); err != nil {
			return err
		}
		return tx.Create(ctx, &repoUser{Name: "bob", Email: "b@example.com"})
	})
	if err != nil {
		t.Fatal(err)
	}
	count, err := repo.Count(ctx)
	if err != nil || count != 2 {
		t.Fatalf("count after commit = %d, %v", count, err)
	}
}

func TestRepoTxRollsBackBusinessError(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	businessErr := errors.New("reject order")
	err := repo.Tx(ctx, func(tx *orm.Repo[repoUser]) error {
		if err := tx.Create(ctx, &repoUser{Name: "alice", Email: "a@example.com"}); err != nil {
			return err
		}
		return businessErr
	})
	if !errors.Is(err, businessErr) {
		t.Fatalf("Tx() error = %v, want original business error", err)
	}
	assertRepoCount(t, repo, 0)
}

func TestRepoTxRollsBackPanic(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	func() {
		defer func() {
			if recovered := recover(); recovered != "boom" {
				t.Fatalf("recovered = %v, want original panic", recovered)
			}
		}()
		_ = repo.Tx(ctx, func(tx *orm.Repo[repoUser]) error {
			if err := tx.Create(ctx, &repoUser{Name: "alice", Email: "a@example.com"}); err != nil {
				return err
			}
			panic("boom")
		})
	}()
	assertRepoCount(t, repo, 0)
}

func TestRepoTxRejectsNilFunction(t *testing.T) {
	repo := newRepo(t)
	err := repo.Tx(context.Background(), nil)
	if errorsx.From(err).Code != errorsx.CodeValidation {
		t.Fatalf("Tx() error = %v, want validation error", err)
	}
}

func assertRepoCount(t *testing.T, repo *orm.Repo[repoUser], want int64) {
	t.Helper()
	count, err := repo.Count(context.Background())
	if err != nil || count != want {
		t.Fatalf("count = %d, %v; want %d", count, err, want)
	}
}
