package quota

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

func fixedNow() time.Time {
	return time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
}

func TestMemoryQuotaWindows(t *testing.T) {
	manager, err := New(NewMemoryStore(), "test", WithNow(fixedNow))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	first, err := manager.Take(ctx, "user-1", 2, PeriodMonth, 1)
	if err != nil || !first.Allowed || first.Used != 1 || first.Remaining != 1 || !first.ResetAt.Equal(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, _ := manager.Take(ctx, "user-1", 2, PeriodMonth, 1)
	if !second.Allowed || second.Used != 2 || second.Remaining != 0 {
		t.Fatalf("second = %+v", second)
	}
	third, err := manager.Take(ctx, "user-1", 2, PeriodMonth, 1)
	if err != nil || third.Allowed || third.Used != 2 {
		t.Fatalf("third = %+v, %v", third, err)
	}
	// 另一个周期 / 另一个 key 独立计数。
	if decision, _ := manager.Take(ctx, "user-1", 2, PeriodDay, 1); !decision.Allowed || decision.Used != 1 {
		t.Fatalf("day = %+v", decision)
	}
	if decision, _ := manager.Take(ctx, "user-2", 2, PeriodMonth, 1); !decision.Allowed || decision.Used != 1 {
		t.Fatalf("user2 = %+v", decision)
	}
	// cost 不能超过剩余。
	other, _ := manager.Take(ctx, "user-3", 5, PeriodHour, 3)
	if !other.Allowed || other.Remaining != 2 {
		t.Fatalf("cost = %+v", other)
	}
	if _, err := manager.Take(ctx, "user-3", 5, PeriodHour, 3); err != nil {
		t.Fatalf("cost denied err = %v", err)
	}
	if decision, _ := manager.Take(ctx, "user-3", 5, PeriodHour, 3); decision.Allowed {
		t.Fatalf("cost should be denied: %+v", decision)
	}
	if err := manager.Reset(ctx, "user-1", PeriodMonth); err != nil {
		t.Fatal(err)
	}
	if decision, _ := manager.Take(ctx, "user-1", 2, PeriodMonth, 1); decision.Used != 1 {
		t.Fatalf("after reset = %+v", decision)
	}
}

func TestRedisQuota(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store, err := NewRedisStore(rdb)
	if err != nil {
		t.Fatal(err)
	}
	manager, _ := New(store, "api", WithNow(fixedNow))
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		decision, err := manager.Take(ctx, "tenant-a", 2, PeriodDay, 1)
		if err != nil || !decision.Allowed {
			t.Fatalf("take %d = %+v, %v", i, decision, err)
		}
	}
	decision, err := manager.Take(ctx, "tenant-a", 2, PeriodDay, 1)
	if err != nil || decision.Allowed {
		t.Fatalf("denied = %+v, %v", decision, err)
	}
	if err := manager.Reset(ctx, "tenant-a", PeriodDay); err != nil {
		t.Fatal(err)
	}
	decision, _ = manager.Take(ctx, "tenant-a", 2, PeriodDay, 1)
	if !decision.Allowed || decision.Used != 1 {
		t.Fatalf("after reset = %+v", decision)
	}
	if _, err := NewRedisStore(nil); err == nil {
		t.Fatal("nil redis should fail")
	}
}

func TestQuotaMiddleware(t *testing.T) {
	manager, _ := New(NewMemoryStore(), "mw", WithNow(fixedNow))
	router := httpx.NewRouter()
	router.GET("/api", func(c *httpx.Ctx) error { return c.OK("ok") }, Middleware(MiddlewareOptions{
		Manager: manager, Limit: 2, Period: PeriodDay,
		KeyFunc: func(*http.Request) string { return "client" },
	}))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api", nil))
		if rec.Code != http.StatusOK || rec.Header().Get("X-Quota-Limit") != "2" {
			t.Fatalf("request %d = %d headers=%v", i, rec.Code, rec.Header())
		}
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api", nil))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("X-Quota-Remaining") != "0" ||
		rec.Header().Get("Retry-After") == "" {
		t.Fatalf("denied = %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != errorsx.CodeTooManyRequests {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

type failingStore struct{}

func (failingStore) Take(context.Context, string, int64, int64, time.Duration) (TakeResult, error) {
	return TakeResult{}, errors.New("redis down")
}
func (failingStore) Reset(context.Context, string) error { return nil }

func TestQuotaMiddlewareFailurePolicy(t *testing.T) {
	manager, _ := New(failingStore{}, "fail")
	next := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }
	closed := Middleware(MiddlewareOptions{Manager: manager, Limit: 1, Period: PeriodDay})(http.HandlerFunc(next))
	rec := httptest.NewRecorder()
	closed.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed = %d", rec.Code)
	}
	open := Middleware(MiddlewareOptions{Manager: manager, Limit: 1, Period: PeriodDay, FailOpen: true})(http.HandlerFunc(next))
	rec = httptest.NewRecorder()
	open.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("open = %d", rec.Code)
	}
	noManager := Middleware(MiddlewareOptions{Limit: 1, Period: PeriodDay})(http.HandlerFunc(next))
	rec = httptest.NewRecorder()
	noManager.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil manager = %d", rec.Code)
	}
}

func TestQuotaValidation(t *testing.T) {
	if _, err := New(nil, ""); err == nil {
		t.Fatal("nil store should fail")
	}
	manager, _ := New(NewMemoryStore(), "")
	ctx := context.Background()
	for _, tc := range []struct {
		key    string
		limit  int64
		period Period
		cost   int64
	}{
		{"", 1, PeriodDay, 1},
		{"k", 0, PeriodDay, 1},
		{"k", 1, PeriodDay, 0},
		{"k", 1, "week", 1},
	} {
		if _, err := manager.Take(ctx, tc.key, tc.limit, tc.period, tc.cost); err == nil {
			t.Fatalf("case %+v should fail", tc)
		}
	}
	if err := manager.Reset(ctx, "", PeriodDay); err == nil {
		t.Fatal("empty key reset should fail")
	}
	if strings.TrimSpace(manager.prefix) == "" {
		t.Fatal("default prefix missing")
	}
}
