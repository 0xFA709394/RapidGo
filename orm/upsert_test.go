package orm_test

import (
	"context"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
)

type upsertUser struct {
	ID     uint   `gorm:"primaryKey"`
	Email  string `gorm:"size:128;uniqueIndex"`
	Name   string `gorm:"size:64"`
	Status string `gorm:"size:32"`
}

func TestRepoUpsertUpdatesOnlyAllowedColumns(t *testing.T) {
	repo := newRepoFor[upsertUser](t)
	ctx := context.Background()
	first := &upsertUser{Email: "a@example.com", Name: "alice", Status: "pending"}
	if err := repo.Upsert(ctx, first, []string{"email"}, []string{"name"}); err != nil {
		t.Fatal(err)
	}
	second := &upsertUser{Email: "a@example.com", Name: "alice2", Status: "active"}
	if err := repo.Upsert(ctx, second, []string{"email"}, []string{"name"}); err != nil {
		t.Fatal(err)
	}

	count, err := repo.Count(ctx)
	if err != nil || count != 1 {
		t.Fatalf("count = %d, %v; want one row", count, err)
	}
	var got upsertUser
	if err := repo.Q(ctx).Where("email = ?", first.Email).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.ID != first.ID || got.Name != "alice2" || got.Status != "pending" {
		t.Fatalf("upserted row = %#v", got)
	}
}

func TestRepoUpsertValidatesColumnsAndModel(t *testing.T) {
	repo := newRepoFor[upsertUser](t)
	ctx := context.Background()
	model := &upsertUser{Email: "a@example.com", Name: "alice"}
	tests := []struct {
		name     string
		model    *upsertUser
		conflict []string
		update   []string
	}{
		{name: "nil model", conflict: []string{"email"}, update: []string{"name"}},
		{name: "empty conflict", model: model, update: []string{"name"}},
		{name: "blank conflict", model: model, conflict: []string{" "}, update: []string{"name"}},
		{name: "empty update", model: model, conflict: []string{"email"}},
		{name: "blank update", model: model, conflict: []string{"email"}, update: []string{" "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := repo.Upsert(ctx, tt.model, tt.conflict, tt.update)
			if errorsx.From(err).Code != errorsx.CodeValidation {
				t.Fatalf("Upsert() error = %v, want validation error", err)
			}
		})
	}
}
