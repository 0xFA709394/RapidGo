package openapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/rapidgo/rapidgo/httpx"
)

// 默认挂载路径。
const (
	DefaultSpecPath = "/openapi.json"
	DefaultDocsPath = "/docs"
)

// Config 文档级配置。
type Config struct {
	Title       string
	Version     string
	Description string
	Contact     *Contact
	License     *License
	Servers     []Server
	Tags        []Tag
	Security    []SecurityRequirement

	// IncludeUndocumented 为 true 时，所有已注册但未标注的路由也会写入文档，
	// 路径参数自动补为必填字符串；默认 false，仅输出显式标注的操作。
	IncludeUndocumented bool
}

// Builder 收集接口标注与可复用 Schema，并据此生成 OpenAPI 文档。
// 标注与路由注册可以任意顺序进行，但 Mount/Build 应在全部路由注册完成后调用。
type Builder struct {
	cfg      Config
	registry *Registry

	mu       sync.RWMutex
	ops      map[string]Operation
	schemes  map[string]*SecurityScheme
	excluded map[string]bool
}

// New 创建文档构建器。
func New(cfg Config) *Builder {
	if strings.TrimSpace(cfg.Title) == "" {
		cfg.Title = "RapidGo API"
	}
	if strings.TrimSpace(cfg.Version) == "" {
		cfg.Version = "1.0.0"
	}
	return &Builder{
		cfg:      cfg,
		registry: NewRegistry(),
		ops:      map[string]Operation{},
		schemes:  map[string]*SecurityScheme{},
		excluded: map[string]bool{},
	}
}

// Registry 返回 Schema 注册表，可用于自定义组件名或预注册类型。
func (b *Builder) Registry() *Registry { return b.registry }

// Schema 返回 v 对应的 Schema（命名结构体自动注册为组件）。
func (b *Builder) Schema(v any) *Schema { return b.registry.SchemaOf(v) }

// Operation 标注一条路由；path 使用 ServeMux 模式（如 "/users/{id}"）。
// 重复标注同一方法+路径时后者覆盖前者。
func (b *Builder) Operation(method, path string, op Operation) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ops[opKey(method, path)] = op
}

// SecurityScheme 注册安全方案，供 Operation.Security 与全局 Security 引用。
func (b *Builder) SecurityScheme(name string, scheme SecurityScheme) {
	if strings.TrimSpace(name) == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.schemes == nil {
		b.schemes = map[string]*SecurityScheme{}
	}
	sc := scheme
	b.schemes[name] = &sc
}

// Build 根据已注册路由生成文档。未标注的路由是否包含由 IncludeUndocumented 决定。
func (b *Builder) Build(r *httpx.Router) *Spec {
	if r == nil {
		return b.emptySpec()
	}

	b.mu.RLock()
	ops := make(map[string]Operation, len(b.ops))
	for k, v := range b.ops {
		ops[k] = cloneOperation(v)
	}
	schemes := make(map[string]*SecurityScheme, len(b.schemes))
	for k, v := range b.schemes {
		sc := *v
		schemes[k] = &sc
	}
	excluded := make(map[string]bool, len(b.excluded))
	for k, v := range b.excluded {
		excluded[k] = v
	}
	b.mu.RUnlock()

	spec := b.emptySpec()
	for _, route := range r.Routes() {
		method := strings.ToUpper(strings.TrimSpace(route.Method))
		pattern := normalizePath(route.Pattern)
		if method == "" || pattern == "" {
			continue
		}
		key := method + " " + pattern
		if excluded[key] {
			continue
		}
		op, documented := ops[key]
		if !documented {
			if !b.cfg.IncludeUndocumented {
				continue
			}
			op = Operation{}
		}
		if op.Hidden {
			continue
		}
		applyDefaults(&op, method, pattern)
		item := spec.Paths[pattern]
		if item == nil {
			item = &PathItem{}
			spec.Paths[pattern] = item
		}
		if !item.set(method, &op) {
			continue
		}
	}
	if len(schemes) > 0 || len(b.registry.Schemas()) > 0 {
		spec.Components = &Components{
			Schemas:         b.registry.Schemas(),
			SecuritySchemes: schemes,
		}
	}
	return spec
}

func (b *Builder) emptySpec() *Spec {
	spec := &Spec{
		OpenAPI: "3.0.3",
		Info: Info{
			Title:       b.cfg.Title,
			Version:     b.cfg.Version,
			Description: b.cfg.Description,
			Contact:     b.cfg.Contact,
			License:     b.cfg.License,
		},
		Servers:  b.cfg.Servers,
		Tags:     b.cfg.Tags,
		Security: b.cfg.Security,
		Paths:    map[string]*PathItem{},
	}
	return spec
}

// JSONHandler 返回文档 JSON 端点；首次请求时构建并缓存。
func (b *Builder) JSONHandler(r *httpx.Router) http.Handler {
	var once sync.Once
	var body []byte
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var err error
		once.Do(func() {
			body, err = json.MarshalIndent(b.Build(r), "", "  ")
		})
		if err != nil {
			http.Error(w, "openapi: encode spec failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if req.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(append(body, '\n'))
	})
}

// Mount 在默认路径挂载 /openapi.json 与 /docs。
func (b *Builder) Mount(r *httpx.Router) error {
	return b.MountAt(r, DefaultSpecPath, DefaultDocsPath)
}

// MountAt 在指定路径挂载文档 JSON 与 Swagger UI 页面。
// 应在全部业务路由注册完成后调用；挂载端点本身不会出现在文档中。
func (b *Builder) MountAt(r *httpx.Router, specPath, docsPath string) error {
	if r == nil {
		return fmt.Errorf("openapi: router required")
	}
	specPath = normalizePath(specPath)
	docsPath = normalizePath(docsPath)
	if specPath == "" || docsPath == "" {
		return fmt.Errorf("openapi: spec and docs paths required")
	}
	if specPath == docsPath {
		return fmt.Errorf("openapi: spec and docs paths must differ")
	}
	for _, route := range r.Routes() {
		if route.Pattern == specPath || route.Pattern == docsPath {
			return fmt.Errorf("openapi: route %s already registered", route.Pattern)
		}
	}
	b.mu.Lock()
	b.excluded[opKey(http.MethodGet, specPath)] = true
	b.excluded[opKey(http.MethodGet, docsPath)] = true
	b.mu.Unlock()
	r.HandleRaw(http.MethodGet, specPath, b.JSONHandler(r))
	r.HandleRaw(http.MethodGet, docsPath, b.DocsHandler(DocsOptions{
		Title:   b.cfg.Title,
		SpecURL: specPath,
	}))
	return nil
}

func cloneOperation(op Operation) Operation {
	out := op
	out.Tags = append([]string(nil), op.Tags...)
	out.Parameters = append([]Parameter(nil), op.Parameters...)
	if op.RequestBody != nil {
		rb := *op.RequestBody
		out.RequestBody = &rb
	}
	if op.Responses != nil {
		out.Responses = make(map[string]Response, len(op.Responses))
		for k, v := range op.Responses {
			out.Responses[k] = v
		}
	}
	if op.Security != nil {
		out.Security = make([]SecurityRequirement, len(op.Security))
		for i, req := range op.Security {
			m := make(SecurityRequirement, len(req))
			for k, v := range req {
				m[k] = append([]string(nil), v...)
			}
			out.Security[i] = m
		}
	}
	return out
}

func applyDefaults(op *Operation, method, pattern string) {
	if len(op.Responses) == 0 {
		op.Responses = map[string]Response{
			"200": ResponseEmpty("OK"),
		}
	}
	if op.OperationID == "" {
		op.OperationID = operationID(method, pattern)
	}
	if len(op.Tags) == 0 {
		op.Tags = []string{autoTag(pattern)}
	}
	for i := range op.Parameters {
		if op.Parameters[i].In == "path" {
			op.Parameters[i].Required = true
		}
	}
	for _, name := range pathParamNames(pattern) {
		if !hasPathParam(op.Parameters, name) {
			op.Parameters = append(op.Parameters, PathParam(name))
		}
	}
}

func hasPathParam(params []Parameter, name string) bool {
	for _, p := range params {
		if p.In == "path" && p.Name == name {
			return true
		}
	}
	return false
}

func (p *PathItem) set(method string, op *Operation) bool {
	switch method {
	case http.MethodGet:
		p.Get = op
	case http.MethodPut:
		p.Put = op
	case http.MethodPost:
		p.Post = op
	case http.MethodDelete:
		p.Delete = op
	case http.MethodOptions:
		p.Options = op
	case http.MethodHead:
		p.Head = op
	case http.MethodPatch:
		p.Patch = op
	case http.MethodTrace:
		p.Trace = op
	default:
		return false
	}
	return true
}

func opKey(method, path string) string {
	return strings.ToUpper(strings.TrimSpace(method)) + " " + normalizePath(path)
}

func normalizePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

var pathParamRe = regexp.MustCompile(`\{([^{}/]+)\}`)

func pathParamNames(pattern string) []string {
	var names []string
	seen := map[string]bool{}
	for _, m := range pathParamRe.FindAllStringSubmatch(pattern, -1) {
		name := strings.TrimSuffix(m[1], "...")
		if name == "" || name == "$" || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

var versionSegmentRe = regexp.MustCompile(`^v\d+$`)

func autoTag(pattern string) string {
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "" || strings.EqualFold(seg, "api") || versionSegmentRe.MatchString(seg) {
			continue
		}
		if strings.HasPrefix(seg, "{") {
			continue
		}
		return seg
	}
	return "default"
}

func operationID(method, pattern string) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(method))
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "" || strings.EqualFold(seg, "api") || versionSegmentRe.MatchString(seg) {
			continue
		}
		if strings.HasPrefix(seg, "{") {
			name := strings.TrimSuffix(strings.Trim(seg, "{}"), "...")
			if name != "" && name != "$" {
				b.WriteString("By")
				b.WriteString(exportName(name))
			}
			continue
		}
		b.WriteString(exportName(seg))
	}
	if b.String() == strings.ToLower(method) {
		b.WriteString("Root")
	}
	return b.String()
}

func exportName(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		switch {
		case r == '-' || r == '_' || r == '.' || r == ' ':
			upper = true
		case upper:
			b.WriteString(strings.ToUpper(string(r)))
			upper = false
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
