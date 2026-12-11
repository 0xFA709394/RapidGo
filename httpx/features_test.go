package httpx_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/rapidgo/rapidgo/jwt"

	"github.com/rapidgo/rapidgo/auth"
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

func TestRegisterValidation(t *testing.T) {
	const tag = "rapidgo_test_business_code"
	if err := httpx.RegisterValidation(tag, func(fl validator.FieldLevel) bool {
		return strings.HasPrefix(fl.Field().String(), "RG-")
	}); err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatal(err)
	}
	if err := httpx.RegisterValidation(tag, func(validator.FieldLevel) bool { return true }); err == nil {
		t.Fatal("expected duplicate tag error")
	}
	if err := httpx.RegisterValidation("", nil); err == nil {
		t.Fatal("expected empty validation error")
	}
	type request struct {
		Code string `json:"code" validate:"rapidgo_test_business_code"`
	}
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/validate", func(c *httpx.Ctx) error {
			var req request
			if err := c.Bind(&req); err != nil {
				return err
			}
			return c.OK(req)
		})
	})
	code, _, _ := doJSON(t, http.MethodPost, ts.URL+"/validate", `{"code":"RG-42"}`, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusOK {
		t.Fatalf("valid custom rule response = %d", code)
	}
	code, env, _ := doJSON(t, http.MethodPost, ts.URL+"/validate", `{"code":"bad"}`, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusBadRequest || env.Code != errorsx.CodeValidation {
		t.Fatalf("custom rule validation = %d %+v", code, env)
	}
}

type formPayload struct {
	Name   string        `form:"name" validate:"required"`
	Age    int           `form:"age" validate:"gte=18"`
	Active bool          `form:"active"`
	Tags   []string      `form:"tags"`
	Dur    time.Duration `form:"dur"`
}

func TestBindURLEncodedForm(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/form", func(c *httpx.Ctx) error {
			var req formPayload
			if err := c.Bind(&req); err != nil {
				return err
			}
			return c.OK(map[string]any{"name": req.Name, "age": req.Age, "active": req.Active, "tags": req.Tags, "dur": req.Dur.String()})
		})
	})
	body := url.Values{"name": {"alice"}, "age": {"30"}, "active": {"true"}, "tags": {"a,b", "c"}, "dur": {"1m30s"}}
	code, env, _ := doJSON(t, http.MethodPost, ts.URL+"/form", body.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=utf-8"})
	if code != http.StatusOK || env.Data["name"] != "alice" || env.Data["active"] != true || env.Data["dur"] != "1m30s" {
		t.Fatalf("form bind = %d %+v", code, env)
	}
	if len(env.Data["tags"].([]any)) != 3 {
		t.Fatalf("form tags = %#v", env.Data["tags"])
	}
	body.Del("name")
	code, env, _ = doJSON(t, http.MethodPost, ts.URL+"/form", body.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if code != http.StatusBadRequest || env.Code != errorsx.CodeValidation {
		t.Fatalf("form validation = %d %+v", code, env)
	}
	code, _, _ = doJSON(t, http.MethodPost, ts.URL+"/form", body.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded; bad"})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid Content-Type = %d", code)
	}
}

func TestBindMultipartForm(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/multipart", func(c *httpx.Ctx) error {
			var req formPayload
			if err := c.Bind(&req); err != nil {
				return err
			}
			return c.OK(map[string]any{"name": req.Name, "age": req.Age, "tags": req.Tags})
		})
	})
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("name", "alice")
	_ = writer.WriteField("age", "30")
	_ = writer.WriteField("active", "true")
	_ = writer.WriteField("tags", "a,b")
	_ = writer.WriteField("tags", "c")
	_ = writer.Close()
	request, _ := http.NewRequest(http.MethodPost, ts.URL+"/multipart", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var env envelope
	_ = json.NewDecoder(response.Body).Decode(&env)
	if response.StatusCode != http.StatusOK || env.Data["name"] != "alice" || len(env.Data["tags"].([]any)) != 3 {
		t.Fatalf("multipart bind = %d %+v", response.StatusCode, env)
	}
}

type testClaims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

func (c *testClaims) Principal() auth.Principal {
	return auth.Principal{UserID: c.Subject, Roles: []string{c.Role}}
}

func TestJWTWithClaims(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/admin", func(c *httpx.Ctx) error {
			claims, ok := middleware.ClaimsFromT[*testClaims](c.R.Context())
			if !ok {
				return errorsx.New(errorsx.CodeInternal, "no claims")
			}
			return c.OK(map[string]any{"role": claims.Role, "uid": claims.Subject})
		}, middleware.JWTWithClaims("s3cret", func() jwt.Claims { return &testClaims{} }),
			middleware.RequireRoles("admin"))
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

func TestRequireRolesAndPermissions(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/admin", func(c *httpx.Ctx) error {
			return c.OK(map[string]any{"uid": middleware.UserIDFrom(c.R.Context())})
		}, middleware.JWT("secret"), middleware.RequireRoles("admin"))
		r.POST("/orders", func(c *httpx.Ctx) error {
			return c.OK(map[string]any{"status": "created"})
		}, middleware.JWT("secret"), middleware.RequirePermissions("order:read", "order:write"))
	})

	adminToken, err := auth.SignToken("secret", auth.NewClaims("test", "admin-1", []string{"admin"}, nil, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	code, env, _ := doJSON(t, http.MethodGet, ts.URL+"/admin", "", map[string]string{"Authorization": "Bearer " + adminToken})
	if code != http.StatusOK || env.Data["uid"] != "admin-1" {
		t.Fatalf("admin request = %d %+v", code, env)
	}

	code, env, _ = doJSON(t, http.MethodGet, ts.URL+"/admin", "", nil)
	if code != http.StatusUnauthorized || env.Code != errorsx.CodeUnauthorized {
		t.Fatalf("missing token = %d %+v", code, env)
	}

	userToken, err := auth.SignToken("secret", auth.NewClaims("test", "user-1", []string{"user"}, []string{"order:read"}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	code, env, _ = doJSON(t, http.MethodGet, ts.URL+"/admin", "", map[string]string{"Authorization": "Bearer " + userToken})
	if code != http.StatusForbidden || env.Code != errorsx.CodeForbidden {
		t.Fatalf("wrong role = %d %+v", code, env)
	}
	code, env, _ = doJSON(t, http.MethodPost, ts.URL+"/orders", "", map[string]string{"Authorization": "Bearer " + userToken})
	if code != http.StatusForbidden || env.Code != errorsx.CodeForbidden {
		t.Fatalf("missing permission = %d %+v", code, env)
	}

	writerToken, err := auth.SignToken("secret", auth.NewClaims("test", "writer-1", nil, []string{"order:read", "order:write"}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	code, env, _ = doJSON(t, http.MethodPost, ts.URL+"/orders", "", map[string]string{"Authorization": "Bearer " + writerToken})
	if code != http.StatusOK || env.Data["status"] != "created" {
		t.Fatalf("authorized writer = %d %+v", code, env)
	}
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

func TestCSVDownload(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/reports.csv", func(c *httpx.Ctx) error {
			return c.CSV(httpx.CSVOptions{Filename: "report.csv", SkipBOM: true}, func(writer *httpx.CSVWriter) error {
				return writer.WriteAll([][]string{{"id", "amount"}, {"42", "99"}})
			})
		})
	})
	response, err := http.Get(ts.URL + "/reports.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	records, err := csv.NewReader(response.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || len(records) != 2 || records[1][0] != "42" || records[1][1] != "99" {
		t.Fatalf("CSV download = %d, %#v", response.StatusCode, records)
	}
}

func TestSSEThroughTimeoutAndRecovery(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.Use(middleware.Recovery(slog.Default()), middleware.Timeout(time.Second))
		r.GET("/events", func(c *httpx.Ctx) error {
			stream, err := c.SSE()
			if err != nil {
				return err
			}
			return stream.Send(httpx.SSEvent{ID: "1", Event: "ready", Data: "ok"})
		})
	})
	response, err := http.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" ||
		!strings.Contains(string(body), "id: 1\nevent: ready\ndata: ok\n\n") {
		t.Fatalf("SSE response = %d, headers = %#v, body = %q", response.StatusCode, response.Header, body)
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
