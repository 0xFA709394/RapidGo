package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/worker"
)

func setup(t *testing.T) (*httpx.Router, *atomic.Int32, *health.Registry) {
	t.Helper()
	jobs := cronx.NewServer(config.Cron{}, nil)
	var runs atomic.Int32
	if err := jobs.Add("report", "@every 1h", func(context.Context) error {
		runs.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := jobs.Add("fail", "@every 1h", func(context.Context) error {
		return errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	pool, err := worker.New(worker.Options{Workers: 2, QueueSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	registry := health.New()
	registry.Register("db", health.CheckerFunc(func(context.Context) error { return nil }))

	handler, err := New(Options{
		Authorize: func(r *http.Request) error {
			if r.Header.Get("X-Admin") != "yes" {
				return errorsx.New(errorsx.CodeUnauthorized, "unauthorized")
			}
			return nil
		},
		Jobs: jobs, Worker: pool, Health: registry,
		RunTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := httpx.NewRouter()
	if err := handler.Register(router); err != nil {
		t.Fatal(err)
	}
	return router, &runs, registry
}

func request(t *testing.T, router *httpx.Router, method, path string, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if auth {
		req.Header.Set("X-Admin", "yes")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAdminAuth(t *testing.T) {
	router, _, _ := setup(t)
	rec := request(t, router, http.MethodGet, "/admin/cron", false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != errorsx.CodeUnauthorized {
		t.Fatalf("body = %s, %v", rec.Body.String(), err)
	}
}

func TestAdminCronEndpoints(t *testing.T) {
	router, runs, _ := setup(t)
	rec := request(t, router, http.MethodGet, "/admin/cron", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data []cronx.JobInfo `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || len(env.Data) != 2 {
		t.Fatalf("jobs = %+v, %v", env.Data, err)
	}
	if runs.Load() != 0 {
		t.Fatalf("job ran unexpectedly")
	}

	rec = request(t, router, http.MethodPost, "/admin/cron/report/run", true)
	if rec.Code != http.StatusOK || runs.Load() != 1 {
		t.Fatalf("run status = %d runs=%d body=%s", rec.Code, runs.Load(), rec.Body.String())
	}
	rec = request(t, router, http.MethodPost, "/admin/cron/missing/run", true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(t, router, http.MethodPost, "/admin/cron/fail/run", true)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("fail status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAdminWorkerAndHealth(t *testing.T) {
	router, _, registry := setup(t)
	rec := request(t, router, http.MethodGet, "/admin/worker", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker status = %d body=%s", rec.Code, rec.Body.String())
	}
	var stats struct {
		Data worker.Stats `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil || stats.Data.Workers != 2 {
		t.Fatalf("stats = %+v, %v", stats.Data, err)
	}

	rec = request(t, router, http.MethodGet, "/admin/health", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d body=%s", rec.Code, rec.Body.String())
	}
	registry.Register("cache", health.CheckerFunc(func(context.Context) error { return errors.New("down") }))
	rec = request(t, router, http.MethodGet, "/admin/health", true)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy status = %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			Status string            `json:"status"`
			Failed map[string]string `json:"failed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Code != errorsx.CodeUnavailable ||
		payload.Data.Status != "unavailable" || payload.Data.Failed["cache"] == "" {
		t.Fatalf("payload = %+v, %v", payload, err)
	}
}

func TestAdminValidationAndDuplicate(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing authorizer should fail")
	}
	if _, err := New(Options{Authorize: func(*http.Request) error { return nil }}); err == nil {
		t.Fatal("missing dependencies should fail")
	}
	jobs := cronx.NewServer(config.Cron{}, nil)
	handler, err := New(Options{Authorize: func(*http.Request) error { return nil }, Jobs: jobs, Prefix: "ops/"})
	if err != nil {
		t.Fatal(err)
	}
	if handler.Prefix() != "/ops" {
		t.Fatalf("prefix = %q", handler.Prefix())
	}
	router := httpx.NewRouter()
	if err := handler.Register(router); err != nil {
		t.Fatal(err)
	}
	if err := handler.Register(router); err == nil {
		t.Fatal("duplicate register should fail")
	}
	if err := handler.Register(nil); err == nil {
		t.Fatal("nil router should fail")
	}
}
