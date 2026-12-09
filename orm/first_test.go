package orm_test

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

func TestRepoFirstWithConditions(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	first := &repoUser{Name: "alice", Email: "same@example.com"}
	second := &repoUser{Name: "alice", Email: "same@example.com"}
	if err := repo.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, second); err != nil {
		t.Fatal(err)
	}

	got, err := repo.First(ctx, func(q *gorm.DB) *gorm.DB {
		return q.Where("email = ?", first.Email)
	})
	if err != nil || got.ID != first.ID {
		t.Fatalf("First() = %#v, %v; want first matching row %d", got, err, first.ID)
	}
	got, err = repo.First(ctx,
		func(q *gorm.DB) *gorm.DB { return q.Where("name = ?", "alice") },
		func(q *gorm.DB) *gorm.DB { return q.Where("id = ?", second.ID) },
	)
	if err != nil || got.ID != second.ID {
		t.Fatalf("First() with combined conditions = %#v, %v", got, err)
	}
}

func TestRepoFirstNotFound(t *testing.T) {
	repo := newRepo(t)
	got, err := repo.First(context.Background(), func(q *gorm.DB) *gorm.DB {
		return q.Where("email = ?", "missing@example.com")
	})
	if got != nil || !errors.Is(err, orm.ErrNotFound) {
		t.Fatalf("First() = %#v, %v", got, err)
	}
	if errorsx.From(err).Code != errorsx.CodeNotFound {
		t.Fatalf("First() error = %v, want CodeNotFound", err)
	}
}

func TestRepoExists(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	if err := repo.Create(ctx, &repoUser{Name: "alice", Email: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		email string
		want  bool
	}{
		{name: "found", email: "a@example.com", want: true},
		{name: "not found", email: "missing@example.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.Exists(ctx, func(q *gorm.DB) *gorm.DB {
				return q.Where("email = ?", tt.email)
			})
			if err != nil || got != tt.want {
				t.Fatalf("Exists() = %t, %v; want %t", got, err, tt.want)
			}
		})
	}
}
