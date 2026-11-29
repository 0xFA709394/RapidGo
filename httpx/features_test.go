package httpx_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

type pageQuery struct {
	Page  int           `form:"page" validate:"gte=0"`
	Tags  []string      `form:"tags"`
	Dur   time.Duration `form:"dur"`
	Query string        `form:"q"`
}

func TestBindQuery(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/search", func(c *httpx.Ctx) error {
			var q pageQuery
			if err := c.BindQuery(&q); err != nil {
				return err
			}
			return c.OK(map[string]any{
				"page": q.Page, "tags": q.Tags, "dur": q.Dur.String(), "q": q.Query,
			})
		})
	})

	code, env, _ := doJSON(t, "GET", ts.URL+"/search?page=3&tags=a,b&dur=1m30s&q=hello", "", nil)
	if code != 200 {
		t.Fatalf("bind query failed: %d %+v", code, env)
	}
	if env.Data["page"].(float64) != 3 {
		t.Fatalf("page: %v", env.Data["page"])
	}
	tags := env.Data["tags"].([]any)
	if len(tags) != 2 || tags[0] != "a" {
		t.Fatalf("tags: %v", tags)
	}
	if env.Data["dur"] != "1m30s" {
		t.Fatalf("duration: %v", env.Data["dur"])
	}
	if env.Data["q"] != "hello" {
		t.Fatalf("q: %v", env.Data["q"])
	}

	// 非法值
	code, env, _ = doJSON(t, "GET", ts.URL+"/search?page=abc", "", nil)
	if code != 400 || env.Code != errorsx.CodeValidation {
		t.Fatalf("invalid page should 400/40001: %d %+v", code, env)
	}
}

type testClaims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

func TestJWTWithClaims(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/admin", func(c *httpx.Ctx) error {
			claims, ok := middleware.ClaimsFromT[*testClaims](c.R.Context())
			if !ok {
				return errorsx.New(errorsx.CodeInternal, "no claims")
			}
			return c.OK(map[string]any{"role": claims.Role, "uid": claims.Subject})
		}, middleware.JWTWithClaims("s3cret", func() jwt.Claims { return &testClaims{} }))
	})

	// 签发自定义 claims token
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, &testClaims{
		Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "u42",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}).SignedString([]byte("s3cret"))
	if err != nil {
		t.Fatal(err)
	}

	code, env, _ := doJSON(t, "GET", ts.URL+"/admin", "", map[string]string{"Authorization": "Bearer " + tok})
	if code != 200 || env.Data["role"] != "admin" || env.Data["uid"] != "u42" {
		t.Fatalf("custom claims failed: %d %+v", code, env)
	}

	// 无 token
	code, env, _ = doJSON(t, "GET", ts.URL+"/admin", "", nil)
	if code != 401 {
		t.Fatalf("missing token: %d", code)
	}
	_ = env
}

func TestRateLimitPerIP(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.Use(middleware.RateLimitPerIP(2, 2, time.Minute)) // 每秒 2 个
		r.GET("/x", func(c *httpx.Ctx) error { return c.OK("ok") })
	})
	allowed := 0
	for i := 0; i < 6; i++ {
		resp, err := http.Get(ts.URL + "/x")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			allowed++
		} else if resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("unexpected status: %d", resp.StatusCode)
		}
	}
	if allowed < 1 || allowed > 3 {
		t.Fatalf("rate limit leaked: allowed=%d", allowed)
	}
}

func TestSaveUpload(t *testing.T) {
	dir := t.TempDir()
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/upload", func(c *httpx.Ctx) error {
			saved, original, err := c.SaveUpload("file", dir, 1<<20)
			if err != nil {
				return err
			}
			return c.OK(map[string]string{"saved": saved, "original": original})
		})
	})

	// multipart 构造
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "hello world.txt")
	_, _ = fw.Write([]byte("file content here"))
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env envelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	if resp.StatusCode != 200 {
		t.Fatalf("upload failed: %d %+v", resp.StatusCode, env)
	}
	data := env.Data
	if data == nil {
		t.Fatalf("original name: %v", data["original"])
	}
	saved := data["saved"].(string)
	if !strings.HasSuffix(saved, ".txt") || strings.ContainsAny(saved, " ") {
		t.Fatalf("saved name not sanitized: %s", saved)
	}
	content, err := os.ReadFile(filepath.Join(dir, saved))
	if err != nil || string(content) != "file content here" {
		t.Fatalf("saved content: %s %v", content, err)
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.1.1.1:5555"
	if middleware.ClientIP(r) != "10.1.1.1" {
		t.Fatalf("remote addr ip: %s", middleware.ClientIP(r))
	}
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 10.0.0.1")
	if middleware.ClientIP(r) != "1.2.3.4" {
		t.Fatalf("xff ip: %s", middleware.ClientIP(r))
	}
	r.Header.Del("X-Forwarded-For")
	r.Header.Set("X-Real-IP", "5.6.7.8")
	if middleware.ClientIP(r) != "5.6.7.8" {
		t.Fatalf("xri ip: %s", middleware.ClientIP(r))
	}
	_ = slog.Default()
}
