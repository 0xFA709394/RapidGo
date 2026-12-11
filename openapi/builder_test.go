package openapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

func noop(*httpx.Ctx) error { return nil }

func testRouter() *httpx.Router {
	r := httpx.NewRouter()
	api := r.Group("/api/v1")
	api.GET("/users/{id}", noop)
	api.POST("/users", noop)
	api.DELETE("/users/{id}", noop)
	r.GET("/healthz", noop)
	return r
}

func TestBuildDocumentedOnly(t *testing.T) {
	r := testRouter()
	b := New(Config{Title: "Demo", Version: "2.0.0", Description: "desc"})
	b.Operation(http.MethodGet, "/api/v1/users/{id}", Operation{
		Summary: "查询用户",
		Responses: map[string]Response{
			"200": ResponseJSON("OK", b.Schema(schemaUser{})),
			"404": ResponseError("not found"),
		},
	})
	b.Operation(http.MethodPost, "/api/v1/users", Operation{
		Summary:     "创建用户",
		RequestBody: JSONRequest(b.Schema(schemaUser{}), true),
		Responses:   map[string]Response{"201": ResponseJSON("created", b.Schema(schemaUser{}))},
	})
	b.Operation(http.MethodDelete, "/api/v1/users/{id}", Operation{
		Summary:   "删除用户",
		Responses: map[string]Response{"204": ResponseEmpty("deleted")},
	})

	spec := b.Build(r)
	if spec.OpenAPI != "3.0.3" || spec.Info.Title != "Demo" || spec.Info.Version != "2.0.0" {
		t.Fatalf("spec header = %+v", spec.Info)
	}
	if len(spec.Paths) != 2 {
		t.Fatalf("paths = %v", keys(spec.Paths))
	}
	if _, ok := spec.Paths["/healthz"]; ok {
		t.Fatal("undocumented route must be omitted")
	}
	item := spec.Paths["/api/v1/users/{id}"]
	if item == nil || item.Get == nil || item.Delete == nil {
		t.Fatalf("item = %+v", item)
	}
	if item.Get.OperationID != "getUsersById" {
		t.Fatalf("operationId = %q", item.Get.OperationID)
	}
	if len(item.Get.Tags) != 1 || item.Get.Tags[0] != "users" {
		t.Fatalf("tags = %v", item.Get.Tags)
	}
	if len(item.Get.Parameters) != 1 || item.Get.Parameters[0].Name != "id" || !item.Get.Parameters[0].Required {
		t.Fatalf("auto path param = %+v", item.Get.Parameters)
	}
	if item.Get.Responses["200"].Content["application/json"].Schema.Ref == "" {
		t.Fatalf("response schema = %+v", item.Get.Responses["200"])
	}
	if len(spec.Paths["/api/v1/users"].Post.RequestBody.Content) == 0 {
		t.Fatal("request body missing")
	}
	if comp := spec.Components; comp == nil || comp.Schemas["schemaUser"] == nil {
		t.Fatalf("components = %+v", comp)
	}
}

func TestBuildAutoPathParamsAndMultipleMethods(t *testing.T) {
	r := httpx.NewRouter()
	r.GET("/orders/{orderID}/items/{itemID}", noop)
	r.PUT("/orders/{orderID}/items/{itemID}", noop)
	b := New(Config{IncludeUndocumented: true})
	b.Operation(http.MethodPut, "/orders/{orderID}/items/{itemID}", Operation{
		Parameters: []Parameter{PathParamWith("itemID", "条目", Integer())},
	})
	spec := b.Build(r)
	item := spec.Paths["/orders/{orderID}/items/{itemID}"]
	if item == nil || item.Get == nil || item.Put == nil {
		t.Fatalf("item = %+v", item)
	}
	if len(item.Put.Parameters) != 2 {
		t.Fatalf("put params = %+v", item.Put.Parameters)
	}
	if item.Put.Parameters[0].Schema == nil || item.Put.Parameters[0].Schema.Type != "integer" {
		t.Fatalf("explicit param schema lost: %+v", item.Put.Parameters[0])
	}
	for _, p := range item.Get.Parameters {
		if !p.Required || p.In != "path" {
			t.Fatalf("auto param not required path: %+v", p)
		}
	}
}

func TestBuildIncludeUndocumentedAndHidden(t *testing.T) {
	r := testRouter()
	b := New(Config{IncludeUndocumented: true})
	b.Operation(http.MethodGet, "/api/v1/users/{id}", Operation{Hidden: true})
	spec := b.Build(r)
	item := spec.Paths["/api/v1/users/{id}"]
	if item != nil && item.Get != nil {
		t.Fatal("hidden operation must be omitted")
	}
	health := spec.Paths["/healthz"]
	if health == nil || health.Get == nil {
		t.Fatalf("healthz missing: %v", keys(spec.Paths))
	}
	if health.Get.OperationID != "getHealthz" {
		t.Fatalf("healthz operationId = %q", health.Get.OperationID)
	}
	if len(health.Get.Responses) != 1 || health.Get.Responses["200"].Description == "" {
		t.Fatalf("default response = %+v", health.Get.Responses)
	}
}

func TestBuildSecuritySchemes(t *testing.T) {
	r := httpx.NewRouter()
	r.GET("/secure", noop)
	b := New(Config{
		IncludeUndocumented: true,
		Security:            []SecurityRequirement{{"bearerAuth": nil}},
	})
	b.SecurityScheme("bearerAuth", BearerAuth("JWT"))
	b.SecurityScheme("apiKey", APIKeyAuth("X-API-Key", "service key"))
	b.Operation(http.MethodGet, "/secure", Operation{
		Security: []SecurityRequirement{{"apiKey": []string{}}},
	})
	spec := b.Build(r)
	if n := len(spec.Security); n != 1 {
		t.Fatalf("global security = %+v", spec.Security)
	}
	if _, ok := spec.Security[0]["bearerAuth"]; !ok {
		t.Fatalf("global security = %+v", spec.Security)
	}
	comp := spec.Components
	if comp == nil || comp.SecuritySchemes["bearerAuth"].Scheme != "bearer" {
		t.Fatalf("security schemes = %+v", comp)
	}
	if comp.SecuritySchemes["apiKey"].In != "header" || comp.SecuritySchemes["apiKey"].Name != "X-API-Key" {
		t.Fatalf("api key scheme = %+v", comp.SecuritySchemes["apiKey"])
	}
	op := spec.Paths["/secure"].Get
	if _, ok := op.Security[0]["apiKey"]; len(op.Security) != 1 || !ok {
		t.Fatalf("operation security = %+v", op.Security)
	}
}

func TestBuildNilRouter(t *testing.T) {
	spec := New(Config{}).Build(nil)
	if spec == nil || spec.Paths == nil || spec.Info.Title != "RapidGo API" || spec.Info.Version != "1.0.0" {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestMountServesSpecAndDocs(t *testing.T) {
	r := httpx.NewRouter()
	r.GET("/ping", noop)
	b := New(Config{Title: "Demo", IncludeUndocumented: true})
	if err := b.MountAt(r, "/spec.json", "/docs"); err != nil {
		t.Fatal(err)
	}

	// 文档端点本身不进入文档。
	specRec := httptest.NewRecorder()
	r.ServeHTTP(specRec, httptest.NewRequest(http.MethodGet, "/spec.json", nil))
	if specRec.Code != http.StatusOK {
		t.Fatalf("spec status = %d", specRec.Code)
	}
	if ct := specRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type = %q", ct)
	}
	var spec Spec
	if err := json.Unmarshal(specRec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode spec: %v\n%s", err, specRec.Body.String())
	}
	if spec.Paths["/ping"] == nil {
		t.Fatalf("ping missing: %v", keys(spec.Paths))
	}
	for _, p := range []string{"/spec.json", "/docs"} {
		if spec.Paths[p] != nil {
			t.Fatalf("docs route %s leaked into spec", p)
		}
	}

	// HEAD 不带 body，POST 返回 405。
	headRec := httptest.NewRecorder()
	r.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/spec.json", nil))
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD = %d, body %q", headRec.Code, headRec.Body.String())
	}
	postRec := httptest.NewRecorder()
	r.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/spec.json", nil))
	if postRec.Code != http.StatusMethodNotAllowed || postRec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST = %d, allow %q", postRec.Code, postRec.Header().Get("Allow"))
	}

	docsRec := httptest.NewRecorder()
	r.ServeHTTP(docsRec, httptest.NewRequest(http.MethodGet, "/docs", nil))
	if docsRec.Code != http.StatusOK {
		t.Fatalf("docs status = %d", docsRec.Code)
	}
	html := docsRec.Body.String()
	for _, want := range []string{"/spec.json", "swagger-ui", "Demo"} {
		if !strings.Contains(html, want) {
			t.Fatalf("docs missing %q:\n%s", want, html)
		}
	}

	if err := b.MountAt(r, "/spec.json", "/docs"); err == nil {
		t.Fatal("duplicate mount should fail")
	}
}

func TestMountRejectsBadPaths(t *testing.T) {
	r := httpx.NewRouter()
	r.GET("/ping", noop)
	b := New(Config{})
	if err := b.MountAt(nil, "", ""); err == nil {
		t.Fatal("nil router should fail")
	}
	if err := b.MountAt(r, "", ""); err == nil {
		t.Fatal("empty paths should fail")
	}
	if err := b.MountAt(r, "/same", "/same"); err == nil {
		t.Fatal("same path should fail")
	}
	r.GET("/taken", noop)
	if err := b.MountAt(r, "/taken", "/docs"); err == nil {
		t.Fatal("conflicting route should fail")
	}
}

func TestJSONHandlerLazyBuild(t *testing.T) {
	r := httpx.NewRouter()
	b := New(Config{IncludeUndocumented: true})
	h := b.JSONHandler(r)
	r.GET("/late", noop)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"/late"`) {
		t.Fatalf("late route missing:\n%s", rec.Body.String())
	}
}

func TestDocsHandlerCustomAssets(t *testing.T) {
	b := New(Config{Title: "X"})
	h := b.DocsHandler(DocsOptions{
		SpecURL:       "/api/openapi.json",
		SwaggerJSURL:  "/assets/swagger.js",
		SwaggerCSSURL: "/assets/swagger.css",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs", nil))
	body := rec.Body.String()
	for _, want := range []string{"/assets/swagger.js", "/assets/swagger.css", "/api/openapi.json"} {
		if !strings.Contains(body, want) {
			t.Fatalf("docs missing %q:\n%s", want, body)
		}
	}
}
