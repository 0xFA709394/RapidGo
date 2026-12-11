package search

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func seedDocs(t *testing.T) *MemoryIndex {
	t.Helper()
	idx := NewMemory()
	docs := []Document{
		{ID: "1", Fields: map[string]any{
			"title": "Go web framework", "body": "RapidGo is a Go framework",
			"price": 10, "category": "dev", "published": true,
		}},
		{ID: "2", Fields: map[string]any{
			"title": "Python web", "body": "Django framework",
			"price": 20, "category": "dev", "published": false,
		}},
		{ID: "3", Fields: map[string]any{
			"title": "订单系统", "body": "订单 查询 系统",
			"price": 30, "category": "biz",
		}},
	}
	if err := idx.Upsert(context.Background(), docs...); err != nil {
		t.Fatal(err)
	}
	return idx
}

func TestTokenize(t *testing.T) {
	cases := map[string][]string{
		"Hello, WORLD!": {"hello", "world"},
		"订单号":           {"订", "订单", "单", "单号", "号"},
		"Go语言订单":        {"go", "语", "语言", "言", "言订", "订", "订单", "单"},
		"   ":           nil,
	}
	for input, want := range cases {
		got := tokenize(input)
		if len(got) != len(want) {
			t.Fatalf("tokenize(%q) = %v, want %v", input, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("tokenize(%q)[%d] = %q, want %q", input, i, got[i], want[i])
			}
		}
	}
}

func TestSearchAndRanking(t *testing.T) {
	idx := seedDocs(t)
	res, err := idx.Search(context.Background(), Query{Text: "go framework"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || len(res.Hits) != 1 || res.Hits[0].ID != "1" || res.Hits[0].Score <= 0 {
		t.Fatalf("res = %+v", res)
	}
	if res.Page != 1 || res.Size != 20 || res.Took <= 0 {
		t.Fatalf("meta = %+v", res)
	}
	// 字段限定。
	res, _ = idx.Search(context.Background(), Query{Text: "web", Fields: []string{"title"}})
	if res.Total != 2 {
		t.Fatalf("title search = %+v", res)
	}
	res, _ = idx.Search(context.Background(), Query{Text: "python", Fields: []string{"body"}})
	if res.Total != 0 {
		t.Fatalf("body search = %+v", res)
	}
	// OR 语义。
	res, _ = idx.Search(context.Background(), Query{Text: "python go", Operator: "or"})
	if res.Total != 2 {
		t.Fatalf("or search = %+v", res)
	}
	// AND 语义。
	res, _ = idx.Search(context.Background(), Query{Text: "python go"})
	if res.Total != 0 {
		t.Fatalf("and search = %+v", res)
	}
}

func TestCJKSearch(t *testing.T) {
	idx := seedDocs(t)
	res, err := idx.Search(context.Background(), Query{Text: "订单"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || res.Hits[0].ID != "3" {
		t.Fatalf("cjk = %+v", res)
	}
	res, _ = idx.Search(context.Background(), Query{Text: "单号"})
	if res.Total != 0 {
		t.Fatalf("cjk wrong term = %+v", res)
	}
}

func TestFilters(t *testing.T) {
	idx := seedDocs(t)
	cases := []struct {
		name    string
		filter  Filter
		wantIDs []string
	}{
		{"eq", Filter{Field: "category", Op: FilterEQ, Value: "dev"}, []string{"1", "2"}},
		{"ne", Filter{Field: "category", Op: FilterNE, Value: "dev"}, []string{"3"}},
		{"in", Filter{Field: "category", Op: FilterIn, Value: []string{"biz"}}, []string{"3"}},
		{"gt", Filter{Field: "price", Op: FilterGT, Value: 15}, []string{"2", "3"}},
		{"gte", Filter{Field: "price", Op: FilterGTE, Value: 20}, []string{"2", "3"}},
		{"lt", Filter{Field: "price", Op: FilterLT, Value: 20}, []string{"1"}},
		{"lte", Filter{Field: "price", Op: FilterLTE, Value: 20}, []string{"1", "2"}},
		{"prefix", Filter{Field: "title", Op: FilterPrefix, Value: "Go"}, []string{"1"}},
		{"exists-true", Filter{Field: "published", Op: FilterExists, Value: true}, []string{"1", "2"}},
		{"exists-false", Filter{Field: "published", Op: FilterExists, Value: false}, []string{"3"}},
		{"bool", Filter{Field: "published", Op: FilterEQ, Value: false}, []string{"2"}},
	}
	for _, tc := range cases {
		res, err := idx.Search(context.Background(), Query{Filters: []Filter{tc.filter}})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(res.Hits) != len(tc.wantIDs) {
			t.Fatalf("%s: hits = %+v", tc.name, res.Hits)
		}
		got := map[string]bool{}
		for _, hit := range res.Hits {
			got[hit.ID] = true
		}
		for _, id := range tc.wantIDs {
			if !got[id] {
				t.Fatalf("%s: missing %s in %+v", tc.name, id, res.Hits)
			}
		}
	}
}

func TestSortAndPagination(t *testing.T) {
	idx := seedDocs(t)
	res, err := idx.Search(context.Background(), Query{Sort: []SortField{{Field: "price", Desc: true}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"3", "2", "1"}
	for i, id := range want {
		if res.Hits[i].ID != id {
			t.Fatalf("desc hits = %+v", res.Hits)
		}
	}
	res, _ = idx.Search(context.Background(), Query{Sort: []SortField{{Field: "price"}}, Page: 2, Size: 1})
	if res.Total != 3 || len(res.Hits) != 1 || res.Hits[0].ID != "2" || res.Page != 2 || res.Size != 1 {
		t.Fatalf("page = %+v", res)
	}
	// 空文本 + 过滤 + 排序。
	res, _ = idx.Search(context.Background(), Query{
		Filters: []Filter{{Field: "category", Op: FilterEQ, Value: "dev"}},
		Sort:    []SortField{{Field: "price"}},
	})
	if res.Total != 2 || res.Hits[0].ID != "1" || res.Hits[1].ID != "2" {
		t.Fatalf("empty query = %+v", res)
	}
}

func TestUpsertDelete(t *testing.T) {
	idx := NewMemory()
	if err := idx.Upsert(context.Background(), Document{ID: "1", Fields: map[string]any{"title": "alpha"}}); err != nil {
		t.Fatal(err)
	}
	if idx.Len() != 1 {
		t.Fatalf("len = %d", idx.Len())
	}
	res, _ := idx.Search(context.Background(), Query{Text: "alpha"})
	if res.Total != 1 {
		t.Fatalf("initial = %+v", res)
	}
	// 覆盖后旧词应消失，新词可搜索。
	if err := idx.Upsert(context.Background(), Document{ID: "1", Fields: map[string]any{"title": "beta"}}); err != nil {
		t.Fatal(err)
	}
	res, _ = idx.Search(context.Background(), Query{Text: "alpha"})
	if res.Total != 0 {
		t.Fatalf("old token still indexed: %+v", res)
	}
	res, _ = idx.Search(context.Background(), Query{Text: "beta"})
	if res.Total != 1 {
		t.Fatalf("new token missing: %+v", res)
	}
	if idx.Len() != 1 {
		t.Fatalf("len after upsert = %d", idx.Len())
	}
	if err := idx.Delete(context.Background(), "1", "missing"); err != nil {
		t.Fatal(err)
	}
	if idx.Len() != 0 {
		t.Fatalf("len after delete = %d", idx.Len())
	}
}

func TestValidation(t *testing.T) {
	idx := NewMemory()
	for _, doc := range []Document{
		{ID: ""},
		{ID: string(make([]byte, 257))},
		{ID: "1", Fields: map[string]any{"": "x"}},
	} {
		if err := idx.Upsert(context.Background(), doc); !errors.Is(err, ErrInvalidDocument) {
			t.Fatalf("doc %+v error = %v", doc, err)
		}
	}
	if _, err := idx.Search(context.Background(), Query{Operator: "xor"}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("operator error = %v", err)
	}
	if _, err := idx.Search(context.Background(), Query{Filters: []Filter{{Field: "", Op: FilterEQ}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("filter field error = %v", err)
	}
	if _, err := idx.Search(context.Background(), Query{Filters: []Filter{{Field: "x", Op: "bad"}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("filter op error = %v", err)
	}
	if _, err := idx.Search(context.Background(), Query{Filters: []Filter{{Field: "x", Op: FilterIn, Value: "not-slice"}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("in value error = %v", err)
	}
	if _, err := idx.Search(context.Background(), Query{Sort: []SortField{{Field: ""}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("sort field error = %v", err)
	}
	// 分页边界。
	res, err := idx.Search(context.Background(), Query{Page: -1, Size: 1000})
	if err != nil || res.Page != 1 || res.Size != 200 {
		t.Fatalf("pagination = %+v, %v", res, err)
	}
}

func TestContextCancel(t *testing.T) {
	idx := seedDocs(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := idx.Search(ctx, Query{Text: "go"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("search cancel = %v", err)
	}
	if err := idx.Upsert(ctx, Document{ID: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("upsert cancel = %v", err)
	}
	if err := idx.Delete(ctx, "1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("delete cancel = %v", err)
	}
}

func TestConcurrent(t *testing.T) {
	idx := NewMemory()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				id := string(rune('a' + i))
				_ = idx.Upsert(context.Background(), Document{ID: id, Fields: map[string]any{"title": "hello world"}})
				_, _ = idx.Search(context.Background(), Query{Text: "hello"})
				_ = idx.Len()
			}
		}(i)
	}
	wg.Wait()
	if idx.Len() > 8 {
		t.Fatalf("len = %d", idx.Len())
	}
}

func TestNumericEqualityAcrossTypes(t *testing.T) {
	idx := NewMemory()
	_ = idx.Upsert(context.Background(), Document{ID: "1", Fields: map[string]any{"price": int64(10)}})
	res, err := idx.Search(context.Background(), Query{Filters: []Filter{{Field: "price", Op: FilterEQ, Value: 10.0}}})
	if err != nil || res.Total != 1 {
		t.Fatalf("numeric eq = %+v, %v", res, err)
	}
}

func TestClear(t *testing.T) {
	idx := seedDocs(t)
	idx.Clear()
	if idx.Len() != 0 {
		t.Fatalf("len = %d", idx.Len())
	}
	res, _ := idx.Search(context.Background(), Query{Text: "go"})
	if res.Total != 0 {
		t.Fatalf("res = %+v", res)
	}
}
