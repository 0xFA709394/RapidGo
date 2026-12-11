package search

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type meiliFake struct {
	mu          sync.Mutex
	documents   []map[string]any
	deleted     []string
	searchBody  map[string]any
	upsertQuery string
	stats       int
}

func (f *meiliFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/indexes/products/documents":
			f.upsertQuery = r.URL.RawQuery
			var docs []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&docs)
			f.documents = append(f.documents, docs...)
			f.stats += len(docs)
			_, _ = w.Write([]byte(`{"taskUid":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/indexes/products/documents/delete-batch":
			var ids []string
			_ = json.NewDecoder(r.Body).Decode(&ids)
			f.deleted = append(f.deleted, ids...)
			f.stats -= len(ids)
			_, _ = w.Write([]byte(`{"taskUid":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/1", r.Method == http.MethodGet && r.URL.Path == "/tasks/2":
			_, _ = w.Write([]byte(`{"uid":1,"status":"succeeded"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/3":
			_, _ = w.Write([]byte(`{"uid":3,"status":"failed","error":{"code":"invalid_document","message":"bad doc"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/indexes/products/search":
			_ = json.NewDecoder(r.Body).Decode(&f.searchBody)
			if f.searchBody["q"] == "bad" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"invalid_search_q","message":"bad query"}`))
				return
			}
			_, _ = w.Write([]byte(`{"hits":[{"id":"p1","name":"Phone","price":10,"_rankingScore":0.9}],"estimatedTotalHits":1,"processingTimeMs":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/indexes/products/stats":
			_ = json.NewEncoder(w).Encode(map[string]any{"numberOfDocuments": f.stats})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found","message":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMeilisearchUpsertDeleteLen(t *testing.T) {
	fake := &meiliFake{}
	srv := fake.server(t)
	index, err := NewMeilisearch(MeilisearchConfig{Host: srv.URL, Index: "products", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := index.Upsert(ctx, Document{ID: "p1", Fields: map[string]any{"name": "Phone", "price": 10.0}}); err != nil {
		t.Fatal(err)
	}
	if fake.upsertQuery != "primaryKey=id" || len(fake.documents) != 1 {
		t.Fatalf("upsert query=%q docs=%v", fake.upsertQuery, fake.documents)
	}
	if fake.documents[0]["id"] != "p1" || fake.documents[0]["name"] != "Phone" {
		t.Fatalf("doc = %v", fake.documents[0])
	}
	if got := index.Len(); got != 1 {
		t.Fatalf("len = %d", got)
	}
	if err := index.Delete(ctx, "p1", "p2"); err != nil {
		t.Fatal(err)
	}
	if len(fake.deleted) != 2 || fake.deleted[0] != "p1" {
		t.Fatalf("deleted = %v", fake.deleted)
	}
	if err := index.Upsert(ctx, Document{}); !errors.Is(err, ErrInvalidDocument) {
		t.Fatalf("empty id = %v", err)
	}
	if err := index.Upsert(ctx); err != nil {
		t.Fatalf("empty upsert = %v", err)
	}
	if err := index.Delete(ctx); err != nil {
		t.Fatalf("empty delete = %v", err)
	}
}

func TestMeilisearchSearchAndFilters(t *testing.T) {
	fake := &meiliFake{}
	srv := fake.server(t)
	index, _ := NewMeilisearch(MeilisearchConfig{Host: srv.URL, Index: "products", HTTPClient: srv.Client()})
	ctx := context.Background()
	result, err := index.Search(ctx, Query{
		Text:   "phone",
		Fields: []string{"name"},
		Filters: []Filter{
			{Field: "category", Op: FilterEQ, Value: "electronics"},
			{Field: "price", Op: FilterGT, Value: 5},
			{Field: "tags", Op: FilterIn, Value: []string{"a", "b"}},
			{Field: "name", Op: FilterPrefix, Value: "Ph"},
			{Field: "stock", Op: FilterExists},
		},
		Sort: []SortField{{Field: "price", Desc: true}},
		Page: 2, Size: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 1 || result.Page != 2 || result.Size != 10 || len(result.Hits) != 1 ||
		result.Hits[0].ID != "p1" || result.Hits[0].Score != 0.9 || result.Hits[0].Fields["name"] != "Phone" {
		t.Fatalf("result = %+v", result)
	}
	body := fake.searchBody
	if body["offset"] != float64(10) || body["limit"] != float64(10) || body["q"] != "phone" {
		t.Fatalf("body = %v", body)
	}
	if body["filter"] != `category = "electronics" AND price > 5 AND tags IN ["a", "b"] AND name STARTS WITH "Ph" AND stock EXISTS` {
		t.Fatalf("filter = %q", body["filter"])
	}
	if fields, ok := body["attributesToSearchOn"].([]any); !ok || len(fields) != 1 || fields[0] != "name" {
		t.Fatalf("fields = %v", body["attributesToSearchOn"])
	}
	if sort, ok := body["sort"].([]any); !ok || len(sort) != 1 || sort[0] != "price:desc" {
		t.Fatalf("sort = %v", body["sort"])
	}
}

func TestMeilisearchErrorsAndValidation(t *testing.T) {
	fake := &meiliFake{}
	srv := fake.server(t)
	index, _ := NewMeilisearch(MeilisearchConfig{Host: srv.URL, Index: "products", HTTPClient: srv.Client()})
	_, err := index.Search(context.Background(), Query{Text: "bad"})
	var meiliErr *MeilisearchError
	if !errors.As(err, &meiliErr) || meiliErr.Status != http.StatusBadRequest || meiliErr.Code != "invalid_search_q" {
		t.Fatalf("error = %v", err)
	}
	if _, err := index.Search(context.Background(), Query{Filters: []Filter{{Field: "bad field", Op: FilterEQ, Value: 1}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("bad field = %v", err)
	}
	if _, err := index.Search(context.Background(), Query{Filters: []Filter{{Field: "x", Op: FilterIn, Value: "not-array"}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("bad in = %v", err)
	}
	if _, err := NewMeilisearch(MeilisearchConfig{}); err == nil {
		t.Fatal("missing host should fail")
	}
	if _, err := NewMeilisearch(MeilisearchConfig{Host: "ftp://x", Index: "i"}); err == nil {
		t.Fatal("bad host should fail")
	}
	if _, err := NewMeilisearch(MeilisearchConfig{Host: "http://localhost", Index: ""}); err == nil {
		t.Fatal("missing index should fail")
	}
}

func TestMeilisearchTaskFailure(t *testing.T) {
	fake := &meiliFake{}
	srv := fake.server(t)
	// 让文档写入返回失败任务 3。
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/documents") {
			_, _ = w.Write([]byte(`{"taskUid":3}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/tasks/3" {
			_, _ = w.Write([]byte(`{"uid":3,"status":"failed","error":{"code":"invalid_document","message":"bad doc"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	index, _ := NewMeilisearch(MeilisearchConfig{Host: srv.URL, Index: "products", HTTPClient: srv.Client(), WaitTimeout: time.Second})
	err := index.Upsert(context.Background(), Document{ID: "p1"})
	var meiliErr *MeilisearchError
	if !errors.As(err, &meiliErr) || !strings.Contains(meiliErr.Message, "bad doc") {
		t.Fatalf("task error = %v", err)
	}
}
