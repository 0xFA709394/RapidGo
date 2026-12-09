package orm_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/orm"
)

func TestOrderByWhitelist(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	_ = repo.Create(ctx, &repoUser{Name: "alice"})
	_ = repo.Create(ctx, &repoUser{Name: "bob"})
	condition, err := orm.OrderBy("-name", orm.SortFields{"name": "name"})
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := repo.List(ctx, 1, 10, condition)
	if err != nil || len(list) != 2 || list[0].Name != "bob" || list[1].Name != "alice" {
		t.Fatalf("sorted list = %#v, %v", list, err)
	}
	for _, expression := range []string{"name;DROP TABLE users", "name,-name,-id,-created_at", "name,,id"} {
		if _, err := orm.OrderBy(expression, orm.SortFields{"name": "name", "id": "id", "created_at": "created_at"}); errorsx.From(err).Code != errorsx.CodeValidation {
			t.Fatalf("sort %q error = %v", expression, err)
		}
	}
	if _, err := orm.OrderBy("name", orm.SortFields{"name": "name;drop"}); err == nil {
		t.Fatal("expected unsafe column error")
	}
}

func TestFiltersWhitelist(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	_ = repo.Create(ctx, &repoUser{Name: "alice", Email: "alice@example.com"})
	_ = repo.Create(ctx, &repoUser{Name: "bob", Email: "bob@example.com"})
	condition, err := orm.Filters(url.Values{"name": []string{"alice"}}, map[string]string{"name": "name"})
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := repo.List(ctx, 1, 10, condition)
	if err != nil || len(list) != 1 || list[0].Name != "alice" {
		t.Fatalf("filtered list = %#v, %v", list, err)
	}
	if _, err := orm.Filters(url.Values{"name = ? OR 1=1": []string{"x"}}, map[string]string{"name": "name"}); err == nil {
		t.Fatal("expected filter injection error")
	}
}

func TestSearchEscapesLikeWildcards(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	for _, name := range []string{"100%_literal", "100ZZ", `a\b`, "abc"} {
		if err := repo.Create(ctx, &repoUser{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	condition, err := orm.Search([]string{"name", "email"}, "100%_")
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := repo.List(ctx, 1, 10, condition)
	if err != nil || len(list) != 1 || list[0].Name != "100%_literal" {
		t.Fatalf("escaped search = %#v, %v", list, err)
	}
	condition, _ = orm.Search([]string{"name"}, `a\b`)
	list, _, err = repo.List(ctx, 1, 10, condition)
	if err != nil || len(list) != 1 || list[0].Name != `a\b` {
		t.Fatalf("backslash search = %#v, %v", list, err)
	}
	condition, _ = orm.Search([]string{"name"}, "")
	list, _, err = repo.List(ctx, 1, 10, condition)
	if err != nil || len(list) != 4 {
		t.Fatalf("empty search = %#v, %v", list, err)
	}
	if _, err := orm.Search([]string{"name;drop"}, "x"); err == nil {
		t.Fatal("expected unsafe search column error")
	}
}
