package orm_test

import (
	"context"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
)

func TestRepoUpsertBatchMixedInsertAndUpdate(t *testing.T) {
	repo := newRepoFor[upsertUser](t)
	ctx := context.Background()
	for _, user := range []*upsertUser{
		{Email: "a@example.com", Name: "alice", Status: "pending"},
		{Email: "b@example.com", Name: "bob", Status: "pending"},
	} {
		if err := repo.Create(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	items := []*upsertUser{
		{Email: "a@example.com", Name: "alice2", Status: "active"},
		{Email: "b@example.com", Name: "bob2", Status: "active"},
		{Email: "c@example.com", Name: "carol", Status: "active"},
	}
	if err := repo.UpsertBatch(ctx, items, []string{"email"}, []string{"name"}); err != nil {
		t.Fatal(err)
	}
	count, err := repo.Count(ctx)
	if err != nil || count != 3 {
		t.Fatalf("count = %d, %v", count, err)
	}
	for email, expected := range map[string]string{
		"a@example.com": "alice2", "b@example.com": "bob2", "c@example.com": "carol",
	} {
		var got upsertUser
		if err := repo.Q(ctx).Where("email = ?", email).First(&got).Error; err != nil {
			t.Fatal(err)
		}
		wantStatus := "active"
		if email != "c@example.com" {
			wantStatus = "pending"
		}
		if got.Name != expected || got.Status != wantStatus {
			t.Fatalf("row %s = %#v", email, got)
		}
	}
}

func TestRepoUpsertBatchValidatesItems(t *testing.T) {
	repo := newRepoFor[upsertUser](t)
	ctx := context.Background()
	items := []*upsertUser{{Email: "new@example.com", Name: "new"}, nil}
	if err := repo.UpsertBatch(ctx, items, []string{"email"}, []string{"name"}); errorsx.From(err).Code != errorsx.CodeValidation {
		t.Fatalf("nil item error = %v", err)
	}
	count, err := repo.Count(ctx)
	if err != nil || count != 0 {
		t.Fatalf("count after rejected batch = %d, %v", count, err)
	}
	if err := repo.UpsertBatch(ctx, nil, nil, nil); err != nil {
		t.Fatalf("empty batch should succeed: %v", err)
	}
	if err := repo.UpsertBatch(ctx, items[:1], nil, []string{"name"}); errorsx.From(err).Code != errorsx.CodeValidation {
		t.Fatalf("missing conflict columns error = %v", err)
	}
}
