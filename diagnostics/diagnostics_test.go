package diagnostics

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

func diagnosticsRouter(t *testing.T) *httpx.Router {
	t.Helper()
	handler, err := New(Options{
		Authorize: func(r *http.Request) error {
			if r.Header.Get("X-Admin") != "yes" {
				return errorsx.New(errorsx.CodeUnauthorized, "unauthorized")
			}
			return nil
		},
		MaxProfileSeconds: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := httpx.NewRouter()
	if err := handler.Register(router); err != nil {
		t.Fatal(err)
	}
	return router
}

func diagRequest(router *httpx.Router, method, path string, auth bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if auth {
		req.Header.Set("X-Admin", "yes")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestDiagnosticsAuthAndInfo(t *testing.T) {
	router := diagnosticsRouter(t)
	if rec := diagRequest(router, http.MethodGet, "/debug/info", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized = %d", rec.Code)
	}
	rec := diagRequest(router, http.MethodGet, "/debug/info", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("info = %d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data Info `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Data.GoVersion == "" || env.Data.Goroutines == 0 {
		t.Fatalf("info = %s, %v", rec.Body.String(), err)
	}
}

func TestDiagnosticsPprofAndVars(t *testing.T) {
	router := diagnosticsRouter(t)
	if rec := diagRequest(router, http.MethodGet, "/debug/pprof/", true); rec.Code != http.StatusOK {
		t.Fatalf("pprof index = %d", rec.Code)
	}
	if rec := diagRequest(router, http.MethodGet, "/debug/pprof/goroutine?debug=1", true); rec.Code != http.StatusOK {
		t.Fatalf("goroutine = %d", rec.Code)
	}
	if rec := diagRequest(router, http.MethodGet, "/debug/pprof/profile?seconds=31", true); rec.Code != http.StatusBadRequest {
		t.Fatalf("profile limit = %d", rec.Code)
	}
	rec := diagRequest(router, http.MethodGet, "/debug/vars", true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "memstats") {
		t.Fatalf("vars = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDiagnosticsSingleMode(t *testing.T) {
	auth := func(*http.Request) error { return nil }
	pprofHandler, err := NewPprof("/ops", auth)
	if err != nil {
		t.Fatal(err)
	}
	router := httpx.NewRouter()
	if err := pprofHandler.Register(router); err != nil {
		t.Fatal(err)
	}
	if rec := diagRequest(router, http.MethodGet, "/ops/pprof/", true); rec.Code != http.StatusOK {
		t.Fatalf("pprof = %d", rec.Code)
	}
	if rec := diagRequest(router, http.MethodGet, "/ops/vars", true); rec.Code != http.StatusNotFound {
		t.Fatalf("vars should be absent = %d", rec.Code)
	}

	expvarHandler, err := NewExpvar("/metrics-debug", auth)
	if err != nil {
		t.Fatal(err)
	}
	router = httpx.NewRouter()
	if err := expvarHandler.Register(router); err != nil {
		t.Fatal(err)
	}
	if rec := diagRequest(router, http.MethodGet, "/metrics-debug/vars", true); rec.Code != http.StatusOK {
		t.Fatalf("vars = %d", rec.Code)
	}
	if rec := diagRequest(router, http.MethodGet, "/metrics-debug/pprof/", true); rec.Code != http.StatusNotFound {
		t.Fatalf("pprof should be absent = %d", rec.Code)
	}
}

func TestDiagnosticsValidationAndConflicts(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing authorizer should fail")
	}
	if _, err := New(Options{Authorize: func(*http.Request) error { return nil }, Prefix: "/"}); err == nil {
		t.Fatal("empty prefix should fail")
	}
	handler, _ := New(Options{Authorize: func(*http.Request) error { return nil }})
	router := httpx.NewRouter()
	router.GET("/debug/other", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := handler.Register(router); err == nil {
		t.Fatal("route conflict should fail")
	}
	router = httpx.NewRouter()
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
