package scaffold

import (
	"encoding/json"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/config"
)

func TestParseFields(t *testing.T) {
	fields, err := ParseFields("name:string,age:int,bio:text,weight:float,ok:bool,born:time")
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 6 {
		t.Fatalf("expected 6 fields, got %d", len(fields))
	}
	if fields[0].Name != "Name" || fields[0].Column != "name" || fields[0].Type != "string" {
		t.Fatalf("unexpected field: %+v", fields[0])
	}
	if fields[1].Name != "Age" || fields[1].Type != "int" {
		t.Fatalf("unexpected field: %+v", fields[1])
	}
	if fields[5].Type != "time.Time" {
		t.Fatalf("time type: %+v", fields[5])
	}

	if _, err := ParseFields("bad"); err == nil {
		t.Fatal("expected error for missing type")
	}
	if _, err := ParseFields("x:unknown"); err == nil {
		t.Fatal("expected error for unknown type")
	}
	if _, err := ParseFields(""); err == nil {
		t.Fatal("expected error for empty spec")
	}
}

func TestCreateProject(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "myapp")
	data := ProjectData{
		Name:         "myapp",
		Module:       "example.com/myapp",
		Framework:    "github.com/rapidgo/rapidgo",
		FrameworkRel: "../rapidgo",
		GoVersion:    "1.22",
	}
	if err := CreateProject(dir, data); err != nil {
		t.Fatal(err)
	}

	// 关键文件存在
	for _, f := range []string{
		"go.mod",
		"cmd/server/main.go",
		"configs/config.yaml",
		"internal/router/router.go",
		"internal/handler/user.go",
		"internal/model/user.go",
		"internal/job/job.go",
		"internal/consumer/consumer.go",
		"static/chat.html",
		"Dockerfile",
		"Makefile",
		"deploy/alert-rules.yml",
		"deploy/grafana-dashboard.json",
		"README.md",
		".gitignore",
	} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("missing %s: %v", f, err)
		}
	}

	// go.mod 渲染正确
	gomod, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
	s := string(gomod)
	if !strings.Contains(s, "module example.com/myapp") {
		t.Fatalf("module not rendered: %s", s)
	}
	if !strings.Contains(s, "replace github.com/rapidgo/rapidgo => ../rapidgo") {
		t.Fatalf("replace not rendered: %s", s)
	}
	if !strings.Contains(s, "go 1.22") {
		t.Fatalf("go version not rendered: %s", s)
	}

	alertSource, _ := os.ReadFile(filepath.Join(dir, "deploy/alert-rules.yml"))
	if !strings.Contains(string(alertSource), "myapp_http_requests_total") {
		t.Fatalf("generated alerts should use project namespace: %s", alertSource)
	}
	dashSource, _ := os.ReadFile(filepath.Join(dir, "deploy/grafana-dashboard.json"))
	if !json.Valid(dashSource) || !strings.Contains(string(dashSource), "myapp_http_requests_total") {
		t.Fatalf("generated dashboard should be valid and namespaced: %s", dashSource)
	}
	var dashboard struct {
		Panels []json.RawMessage `json:"panels"`
	}
	if err := json.Unmarshal(dashSource, &dashboard); err != nil {
		t.Fatal(err)
	}
	if len(dashboard.Panels) < 8 {
		t.Fatalf("generated dashboard panels = %d, want >= 8", len(dashboard.Panels))
	}
	if !strings.Contains(string(alertSource), "groups:") || !strings.Contains(string(alertSource), "alert:") {
		t.Fatalf("generated alerts should contain rules: %s", alertSource)
	}

	mainSource, _ := os.ReadFile(filepath.Join(dir, "cmd/server/main.go"))
	if !strings.Contains(string(mainSource), "SetBuildInfo") {
		t.Fatalf("generated server should set build info: %s", mainSource)
	}

	// config.yaml 渲染并可通过框架校验
	loaded, err := config.Load(filepath.Join(dir, "configs/config.yaml"))
	if err != nil {
		t.Fatalf("generated config should load: %v", err)
	}
	if loaded.App.Name != "myapp" {
		t.Fatalf("generated app name = %q", loaded.App.Name)
	}
	cfg, _ := os.ReadFile(filepath.Join(dir, "configs/config.yaml"))
	if !strings.Contains(string(cfg), "name: myapp") {
		t.Fatalf("app name not rendered: %s", string(cfg))
	}

	routerSource, _ := os.ReadFile(filepath.Join(dir, "internal/router/router.go"))
	if !strings.Contains(string(routerSource), "middleware.CORSWithOptions") ||
		strings.Contains(string(routerSource), "AllowCredentials") {
		t.Fatalf("generated CORS should use explicit credential-safe options: %s", routerSource)
	}
	if !strings.Contains(string(routerSource), "middleware.AccessLogWithOptions") ||
		!strings.Contains(string(routerSource), "AccessLogTrustProxy") {
		t.Fatalf("generated access log should expose proxy trust configuration: %s", routerSource)
	}
	if !strings.Contains(string(cfg), "access_log_trust_proxy: false") {
		t.Fatalf("generated config should default to untrusted proxies: %s", cfg)
	}
	if !strings.Contains(string(routerSource), "openapi.New") ||
		!strings.Contains(string(routerSource), "docs.Mount(r)") {
		t.Fatalf("generated router should mount OpenAPI docs: %s", routerSource)
	}

	// 模板残留未渲染变量检查
	walk := func(root string) {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, ".tmpl") {
				return nil
			}
			data, _ := os.ReadFile(path)
			if strings.Contains(string(data), "{{.Name}}") || strings.Contains(string(data), "{{.Module}}") {
				t.Errorf("unrendered template var in %s", path)
			}
			return nil
		})
	}
	walk(dir)
}

func TestInsertRouterRegistration(t *testing.T) {
	routerSrc := `package router

func Register() {
	// ---- gen crud registration marker ----
	// existing
}
`
	f := filepath.Join(t.TempDir(), "router.go")
	if err := os.WriteFile(f, []byte(routerSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	snippet := "\t// Order CRUD\n\tNewOrderHandler(db).Register(api)\n"
	out, changed, err := InsertRouterRegistration(f, snippet)
	if err != nil || !changed {
		t.Fatalf("insert: changed=%v err=%v", changed, err)
	}
	if !strings.Contains(out, "NewOrderHandler") {
		t.Fatalf("snippet missing: %s", out)
	}
	// 写回后再插入应幂等（CLI 负责写文件，函数只读改）
	if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	_, changed, err = InsertRouterRegistration(f, snippet)
	if err != nil || changed {
		t.Fatalf("idempotency: changed=%v err=%v", changed, err)
	}
}

func TestInsertAutoMigrate(t *testing.T) {
	mainSrc := `package main

func main() {
	db.AutoMigrate(
		&model.User{},
		&im.StoredMessage{},
	)
}
`
	f := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(f, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	out, changed, err := InsertAutoMigrate(f, "Order")
	if err != nil || !changed {
		t.Fatalf("insert: changed=%v err=%v", changed, err)
	}
	if !strings.Contains(out, "&model.Order{},") {
		t.Fatalf("entry missing: %s", out)
	}
	// 写回后幂等
	if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	_, changed, err = InsertAutoMigrate(f, "Order")
	if err != nil || changed {
		t.Fatalf("idempotency: changed=%v err=%v", changed, err)
	}
	// 已有 User 登记时不重复
	out, changed, err = InsertAutoMigrate(f, "User")
	if err != nil || changed {
		t.Fatalf("existing model: changed=%v err=%v", changed, err)
	}
}

func TestRenderCrudWithoutStringFields(t *testing.T) {
	fields, _ := ParseFields("age:int,active:bool")
	files, _, err := RenderCrud(CrudData{
		Name: "Metric", NameLower: "metric", Table: "metrics",
		Module: "example.com/app", Framework: "github.com/rapidgo/rapidgo", Fields: fields,
	})
	if err != nil {
		t.Fatal(err)
	}
	source := string(files["internal/handler/metric.go"])
	if strings.Contains(source, "orm.Search") {
		t.Fatal("numeric-only model should not generate text search")
	}
	if _, err := format.Source([]byte(source)); err != nil {
		t.Fatalf("handler format: %v", err)
	}
}

func TestRenderCrud(t *testing.T) {
	fields, _ := ParseFields("title:string,amount:float")
	data := CrudData{
		Name: "Order", NameLower: "order", Table: "orders",
		Module: "example.com/app", Framework: "github.com/rapidgo/rapidgo",
		Fields: fields,
	}
	files, reg, err := RenderCrud(data)
	if err != nil {
		t.Fatal(err)
	}
	modelSrc := string(files["internal/model/order.go"])
	handlerSrc := string(files["internal/handler/order.go"])
	for _, want := range []string{"type Order struct", "Title string", `json:"title"`} {
		if !strings.Contains(modelSrc, want) {
			t.Fatalf("model missing %q:\n%s", want, modelSrc)
		}
	}
	for _, want := range []string{"NewOrderHandler", "/orders", "orderReq struct", "Amount", "ListCursor", "OrderBy", "Search"} {
		if !strings.Contains(handlerSrc, want) {
			t.Fatalf("handler missing %q", want)
		}
	}
	if _, err := format.Source([]byte(handlerSrc)); err != nil {
		t.Fatalf("handler format: %v", err)
	}
	if !strings.Contains(reg, "handler.NewOrderHandler(deps.DB).Register(api)") {
		t.Fatalf("registration snippet wrong: %s", reg)
	}
}

func TestCreateProjectSanitizesMetricNamespace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-app")
	if err := CreateProject(dir, ProjectData{Name: "my-app", Module: "example.com/my-app", Framework: "github.com/rapidgo/rapidgo", FrameworkRel: "./rapidgo", GoVersion: "1.27"}); err != nil {
		t.Fatal(err)
	}
	alerts, err := os.ReadFile(filepath.Join(dir, "deploy/alert-rules.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(alerts), "my_app_http_requests_total") || strings.Contains(string(alerts), "my-app_http_requests_total") {
		t.Fatalf("alert namespace not sanitized:\n%s", alerts)
	}
	dash, err := os.ReadFile(filepath.Join(dir, "deploy/grafana-dashboard.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(dash) || !strings.Contains(string(dash), "my_app_http_requests_total") {
		t.Fatalf("dashboard namespace not sanitized:\n%s", dash)
	}
}
