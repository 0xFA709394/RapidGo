package httpx_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func setup(t *testing.T, reg func(r *httpx.Router)) *httptest.Server {
	t.Helper()
	s := httpx.NewServer(config.HTTP{Addr: ":0", ShutdownTimeout: time.Second}, slog.Default())
	r := s.Router()
	reg(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts
}

type envelope struct {
	Code int            `json:"code"`
	Msg  string         `json:"msg"`
	Data map[string]any `json:"data"`
}

func doJSON(t *testing.T, method, url string, body string, hdr map[string]string) (int, envelope, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env envelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return resp.StatusCode, env, resp.Header
}

func TestRouterGroupsAndParams(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		api := r.Group("/api/v1")
		api.GET("/ping", func(c *httpx.Ctx) error { return c.OK(map[string]any{"pong": 1}) })
		api.GET("/users/{id}", func(c *httpx.Ctx) error {
			return c.OK(map[string]any{"id": c.Param("id"), "page": c.QueryInt("page", 1)})
		})
		// 嵌套分组前缀与中间件叠加
		admin := api.Group("/admin")
		admin.GET("/stats", func(c *httpx.Ctx) error { return c.OK(nil) })
	})

	code, env, _ := doJSON(t, "GET", ts.URL+"/api/v1/ping", "", nil)
	if code != 200 || env.Code != 0 || env.Data["pong"].(float64) != 1 {
		t.Fatalf("ping failed: %d %+v", code, env)
	}

	code, env, _ = doJSON(t, "GET", ts.URL+"/api/v1/users/42?page=3", "", nil)
	if env.Data["id"] != "42" || env.Data["page"].(float64) != 3 {
		t.Fatalf("param/query failed: %+v", env.Data)
	}

	code, _, _ = doJSON(t, "GET", ts.URL+"/api/v1/admin/stats", "", nil)
	if code != 200 {
		t.Fatalf("nested group failed: %d", code)
	}

	code, env, _ = doJSON(t, "GET", ts.URL+"/api/v1/missing", "", nil)
	if code != 404 {
		t.Fatalf("expected 404, got %d", code)
	}
}

func TestBindAndValidation(t *testing.T) {
	type userForm struct {
		Name string `json:"name" validate:"required"`
		Age  int    `json:"age" validate:"gte=0,lte=150"`
	}
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/users", func(c *httpx.Ctx) error {
			var f userForm
			if err := c.Bind(&f); err != nil {
				return err
			}
			return c.OK(f)
		})
	})

	code, env, _ := doJSON(t, "POST", ts.URL+"/users", `{"name":"alice","age":18}`, nil)
	if code != 200 || env.Data["name"] != "alice" {
		t.Fatalf("bind ok failed: %d %+v", code, env)
	}

	code, env, _ = doJSON(t, "POST", ts.URL+"/users", `{"age":200}`, nil)
	if code != 400 || env.Code != errorsx.CodeValidation {
		t.Fatalf("validation failed: %d %+v", code, env)
	}
	if env.Msg == "" || !strings.Contains(env.Msg, "Name") {
		t.Fatalf("validation msg should mention field: %s", env.Msg)
	}

	code, env, _ = doJSON(t, "POST", ts.URL+"/users", `not-json`, nil)
	if code != 400 || env.Code != errorsx.CodeBadRequest {
		t.Fatalf("bad json failed: %d %+v", code, env)
	}
}

func TestErrorEnvelope(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/boom", func(c *httpx.Ctx) error {
			return errorsx.New(errorsx.CodeNotFound, "no such thing")
		})
		r.GET("/wrapped", func(c *httpx.Ctx) error {
			return errorsx.Wrap(errors.New("root cause"), errorsx.CodeDB, "db down")
		})
	})
	code, env, _ := doJSON(t, "GET", ts.URL+"/boom", "", nil)
	if code != 404 || env.Code != errorsx.CodeNotFound || env.Msg != "no such thing" {
		t.Fatalf("error envelope failed: %d %+v", code, env)
	}
	code, _, _ = doJSON(t, "GET", ts.URL+"/wrapped", "", nil)
	if code != 500 {
		t.Fatalf("wrapped db error should map to 500, got %d", code)
	}
}

func TestMiddlewareChain(t *testing.T) {
	base := slog.New(slog.NewTextHandler(&testBuf{}, nil))
	token, err := middleware.SignToken("testsecret", "rapidgo", "u123", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	ts := setup(t, func(r *httpx.Router) {
		r.Use(middleware.Recovery(base), middleware.RequestID(base), middleware.AccessLog(base))
		api := r.Group("/api", middleware.JWT("testsecret"), middleware.RateLimit(1000, 1000))
		api.GET("/me", func(c *httpx.Ctx) error {
			if middleware.UserIDFrom(c.R.Context()) != "u123" {
				return errorsx.New(errorsx.CodeForbidden, "who are you")
			}
			if httpx.RequestIDFrom(c.R.Context()) == "" {
				return errorsx.New(errorsx.CodeInternal, "no request id")
			}
			return c.OK(map[string]any{"uid": middleware.UserIDFrom(c.R.Context())})
		})
		r.GET("/panic", func(c *httpx.Ctx) error { panic("boom") })
	})

	// 无 token -> 401
	code, env, _ := doJSON(t, "GET", ts.URL+"/api/me", "", nil)
	if code != 401 || env.Code != errorsx.CodeUnauthorized {
		t.Fatalf("jwt missing failed: %d %+v", code, env)
	}

	// 有 token -> 200 且取到 uid / request id
	code, env, hdr := doJSON(t, "GET", ts.URL+"/api/me", "", map[string]string{"Authorization": "Bearer " + token})
	if code != 200 || env.Data["uid"] != "u123" {
		t.Fatalf("jwt ok failed: %d %+v", code, env)
	}
	if hdr.Get("X-Request-ID") == "" {
		t.Fatal("request id header missing")
	}

	// panic -> 500 统一格式
	code, env, _ = doJSON(t, "GET", ts.URL+"/panic", "", nil)
	if code != 500 || env.Code != errorsx.CodeInternal {
		t.Fatalf("recovery failed: %d %+v", code, env)
	}
}

type testBuf struct{ b []byte }

func (b *testBuf) Write(p []byte) (int, error) { b.b = append(b.b, p...); return len(p), nil }
func (b *testBuf) String() string              { return string(b.b) }

func TestCORSPreflight(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.Use(middleware.CORS([]string{"https://app.example.com"}))
		r.GET("/x", func(c *httpx.Ctx) error { return c.OK(nil) })
	})
	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/x", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight should 204, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Fatal("CORS origin header missing")
	}
}

func TestTimeoutMiddleware(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.Use(middleware.Timeout(100 * time.Millisecond))
		r.GET("/slow", func(c *httpx.Ctx) error {
			time.Sleep(300 * time.Millisecond)
			return c.OK("late")
		})
		r.GET("/fast", func(c *httpx.Ctx) error { return c.OK("fast") })
	})
	code, env, _ := doJSON(t, "GET", ts.URL+"/slow", "", nil)
	if code != http.StatusGatewayTimeout || env.Code != errorsx.CodeTimeout {
		t.Fatalf("timeout failed: %d %+v", code, env)
	}
	code, _, _ = doJSON(t, "GET", ts.URL+"/fast", "", nil)
	if code != 200 {
		t.Fatalf("fast request failed: %d", code)
	}
}

func TestServerLifecycle(t *testing.T) {
	cfg := config.HTTP{Addr: "127.0.0.1:0", ShutdownTimeout: time.Second}
	s := httpx.NewServer(cfg, slog.Default())
	s.Router().GET("/hi", func(c *httpx.Ctx) error { return c.OK("hi") })

	ctx := context.Background()
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if s.Name() != "http" {
		t.Fatalf("unexpected name %s", s.Name())
	}
}

func TestPageOKShape(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/list", func(c *httpx.Ctx) error { return c.PageOK([]string{"a", "b"}, 42) })
	})
	code, env, _ := doJSON(t, "GET", ts.URL+"/list", "", nil)
	list := env.Data["list"].([]any)
	if code != 200 || len(list) != 2 || env.Data["total"].(float64) != 42 {
		t.Fatalf("page shape failed: %d %+v", code, env)
	}
}

func TestRawHandlerMount(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.HandleRaw(http.MethodGet, "/raw", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		}))
	})
	resp, err := http.Get(ts.URL + "/raw")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("raw handler failed: %d", resp.StatusCode)
	}
}
