package openapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
)

// Schema 是 JSON Schema 子集（OpenAPI 3.0 方言）。
type Schema struct {
	Ref                  string             `json:"$ref,omitempty"`
	Type                 string             `json:"type,omitempty"`
	Format               string             `json:"format,omitempty"`
	Title                string             `json:"title,omitempty"`
	Description          string             `json:"description,omitempty"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	AdditionalProperties any                `json:"additionalProperties,omitempty"`
	Enum                 []any              `json:"enum,omitempty"`
	Example              any                `json:"example,omitempty"`
	Default              any                `json:"default,omitempty"`
	Nullable             bool               `json:"nullable,omitempty"`
	ReadOnly             bool               `json:"readOnly,omitempty"`
	WriteOnly            bool               `json:"writeOnly,omitempty"`
	Deprecated           bool               `json:"deprecated,omitempty"`
	MinLength            *int               `json:"minLength,omitempty"`
	MaxLength            *int               `json:"maxLength,omitempty"`
	Minimum              *float64           `json:"minimum,omitempty"`
	Maximum              *float64           `json:"maximum,omitempty"`
	MinItems             *int               `json:"minItems,omitempty"`
	MaxItems             *int               `json:"maxItems,omitempty"`
	Pattern              string             `json:"pattern,omitempty"`
	OneOf                []*Schema          `json:"oneOf,omitempty"`
	AllOf                []*Schema          `json:"allOf,omitempty"`
	AnyOf                []*Schema          `json:"anyOf,omitempty"`
}

// String 构造字符串 Schema。
func String() *Schema { return &Schema{Type: "string"} }

// Integer 构造整数 Schema。
func Integer() *Schema { return &Schema{Type: "integer"} }

// Number 构造浮点数 Schema。
func Number() *Schema { return &Schema{Type: "number"} }

// Boolean 构造布尔 Schema。
func Boolean() *Schema { return &Schema{Type: "boolean"} }

// Object 构造对象 Schema。
func Object() *Schema { return &Schema{Type: "object"} }

// Array 构造数组 Schema。
func Array(items *Schema) *Schema { return &Schema{Type: "array", Items: items} }

// Ref 引用 components.schemas 中已注册的组件。
func Ref(name string) *Schema {
	return &Schema{Ref: "#/components/schemas/" + name}
}

// Any 表示任意 JSON 值。
func Any() *Schema { return &Schema{} }

// ---- 反射注册表 ----

var (
	timeType     = reflect.TypeOf(time.Time{})
	durationType = reflect.TypeOf(time.Duration(0))
	urlType      = reflect.TypeOf(url.URL{})
	uuidType     = reflect.TypeOf(uuid.UUID{})
	rawMessage   = reflect.TypeOf(json.RawMessage(nil))
)

// Registry 把 Go 类型转换为 Schema，并为命名结构体生成去重的 components。
// Registry 可并发调用；同一类型始终复用同一个组件名。
type Registry struct {
	mu      sync.Mutex
	schemas map[string]*Schema
	byType  map[reflect.Type]string
	names   map[string]reflect.Type
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{
		schemas: map[string]*Schema{},
		byType:  map[reflect.Type]string{},
		names:   map[string]reflect.Type{},
	}
}

// SchemaOf 返回 v 对应的 Schema；nil 或未知类型返回任意值 Schema。
// 命名结构体会生成 components.schemas 引用。
func (r *Registry) SchemaOf(v any) *Schema {
	if v == nil {
		return Any()
	}
	return r.SchemaOfType(reflect.TypeOf(v))
}

// SchemaOfType 返回类型 t 对应的 Schema。
func (r *Registry) SchemaOfType(t reflect.Type) *Schema {
	if t == nil {
		return Any()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.schemaOf(t)
}

// Register 以指定组件名注册类型（同名已注册时复用原组件）。空名使用类型名。
func (r *Registry) Register(name string, v any) *Schema {
	if v == nil {
		return Any()
	}
	t := reflect.TypeOf(v)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.byType[t]; ok {
		return Ref(existing)
	}
	if name == "" {
		name = componentBaseName(t)
	}
	if name == "" {
		return r.schemaOf(t)
	}
	name = r.uniqueName(name, t)
	r.byType[t] = name
	r.names[name] = t
	placeholder := Object()
	r.schemas[name] = placeholder
	if t.Kind() == reflect.Struct {
		r.fill(placeholder, t)
	} else {
		*placeholder = *r.schemaOf(t)
	}
	return Ref(name)
}

// Schemas 返回已注册组件（浅拷贝，Schema 指针共享，供序列化使用）。
func (r *Registry) Schemas() map[string]*Schema {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]*Schema, len(r.schemas))
	for k, v := range r.schemas {
		out[k] = v
	}
	return out
}

// schemaOf 处理类型并递归构建组件；调用方必须持有 r.mu。
func (r *Registry) schemaOf(t reflect.Type) *Schema {
	if t == nil {
		return Any()
	}
	if t.Kind() == reflect.Pointer {
		s := r.schemaOf(t.Elem())
		if s.Ref == "" {
			s.Nullable = true
		}
		return s
	}

	// 常见协议类型优先于底层 Kind 处理。
	switch t {
	case timeType:
		return &Schema{Type: "string", Format: "date-time"}
	case durationType:
		return &Schema{Type: "integer", Format: "int64"}
	case urlType:
		return &Schema{Type: "string", Format: "uri"}
	case uuidType:
		return &Schema{Type: "string", Format: "uuid"}
	case rawMessage:
		return Any()
	}

	switch t.Kind() {
	case reflect.Bool:
		return Boolean()
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint64:
		return &Schema{Type: "integer", Format: "int64"}
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return &Schema{Type: "integer", Format: "int32"}
	case reflect.Float32:
		return &Schema{Type: "number", Format: "float"}
	case reflect.Float64:
		return &Schema{Type: "number", Format: "double"}
	case reflect.String:
		return String()
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return &Schema{Type: "string", Format: "byte"}
		}
		return Array(r.schemaOf(t.Elem()))
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return &Schema{Type: "object", AdditionalProperties: Any()}
		}
		return &Schema{Type: "object", AdditionalProperties: r.schemaOf(t.Elem())}
	case reflect.Interface:
		return Any()
	case reflect.Struct:
		name := componentBaseName(t)
		if name == "" {
			// 匿名结构体内联，避免产生不可读的组件名。
			s := Object()
			r.fill(s, t)
			return s
		}
		if existing, ok := r.byType[t]; ok {
			return Ref(existing)
		}
		name = r.uniqueName(name, t)
		r.byType[t] = name
		r.names[name] = t
		placeholder := Object()
		r.schemas[name] = placeholder
		r.fill(placeholder, t)
		return Ref(name)
	default:
		return Any()
	}
}

// fill 把结构体字段写入 schema；调用方必须持有 r.mu。
func (r *Registry) fill(s *Schema, t reflect.Type) {
	s.Type = "object"
	s.Properties = map[string]*Schema{}
	var required []string
	r.collectFields(t, s.Properties, &required, map[reflect.Type]bool{})
	if len(required) > 0 {
		s.Required = required
	}
}

func (r *Registry) collectFields(t reflect.Type, props map[string]*Schema, required *[]string, seen map[reflect.Type]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" && !f.Anonymous {
			continue
		}
		name, opts := parseJSONTag(f.Tag.Get("json"))
		if name == "-" {
			continue
		}
		ft := f.Type
		if name == "" {
			// 匿名内嵌结构体按 encoding/json 规则提升字段。
			inner := ft
			for inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			if f.Anonymous && inner.Kind() == reflect.Struct && inner != timeType && inner != urlType {
				r.collectFields(inner, props, required, seen)
				continue
			}
			name = f.Name
		}
		if _, exists := props[name]; exists {
			continue
		}
		schema := r.schemaOf(ft)
		applyTags(schema, f.Tag)
		applyValidation(schema, f.Tag.Get("validate"), ft)
		if strings.Contains(opts, "omitempty") && schema.Nullable == false && ft.Kind() == reflect.Pointer && schema.Ref == "" {
			schema.Nullable = true
		}
		props[name] = schema
		if hasValidation(f.Tag.Get("validate"), "required") {
			*required = append(*required, name)
		}
	}
}

func (r *Registry) uniqueName(name string, t reflect.Type) string {
	if existing, ok := r.names[name]; !ok || existing == t {
		return name
	}
	if pkg := packageName(t); pkg != "" {
		candidate := pkg + "." + name
		if existing, ok := r.names[candidate]; !ok || existing == t {
			return candidate
		}
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s%d", name, i)
		if existing, ok := r.names[candidate]; !ok || existing == t {
			return candidate
		}
	}
}

func componentBaseName(t reflect.Type) string {
	if t.Name() == "" {
		return ""
	}
	return t.Name()
}

func packageName(t reflect.Type) string {
	pkg := t.PkgPath()
	if pkg == "" {
		return ""
	}
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[i+1:]
	}
	return strings.ReplaceAll(pkg, "-", "_")
}

func parseJSONTag(tag string) (name, opts string) {
	if tag == "" {
		return "", ""
	}
	if i := strings.IndexByte(tag, ','); i >= 0 {
		return tag[:i], tag[i+1:]
	}
	return tag, ""
}

// applyTags 应用描述、示例、格式等结构化标签。
func applyTags(s *Schema, tag reflect.StructTag) {
	if s == nil {
		return
	}
	if v := tag.Get("doc"); v != "" {
		s.Description = v
	} else if v := tag.Get("description"); v != "" {
		s.Description = v
	}
	if v := tag.Get("format"); v != "" {
		s.Format = v
	}
	if v := tag.Get("example"); v != "" {
		s.Example = parseScalar(v, s.Type)
	}
	if v := tag.Get("default"); v != "" {
		s.Default = parseScalar(v, s.Type)
	}
	if tag.Get("deprecated") == "true" {
		s.Deprecated = true
	}
}

// applyValidation 把 go-playground/validator 标签映射为 JSON Schema 约束。
func applyValidation(s *Schema, validate string, t reflect.Type) {
	if s == nil || validate == "" || s.Ref != "" {
		return
	}
	kind := t
	for kind.Kind() == reflect.Pointer {
		kind = kind.Elem()
	}
	for _, rule := range strings.Split(validate, ",") {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		key, value, _ := strings.Cut(rule, "=")
		switch key {
		case "required", "omitempty", "dive":
			// required 由调用方收集；omitempty 不影响 Schema。
		case "email":
			s.Format = "email"
		case "url", "uri":
			s.Format = "uri"
		case "uuid", "uuid4":
			s.Format = "uuid"
		case "datetime":
			s.Format = "date-time"
		case "date":
			s.Format = "date"
		case "ipv4":
			s.Format = "ipv4"
		case "ipv6":
			s.Format = "ipv6"
		case "min", "gte":
			applyBound(s, kind, value, true)
		case "max", "lte":
			applyBound(s, kind, value, false)
		case "len":
			applyBound(s, kind, value, true)
			applyBound(s, kind, value, false)
		case "oneof":
			s.Enum = enumValues(value, kind.Kind())
		}
	}
}

func applyBound(s *Schema, t reflect.Type, raw string, lower bool) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return
	}
	switch t.Kind() {
	case reflect.String:
		if lower {
			s.MinLength = &n
		} else {
			s.MaxLength = &n
		}
	case reflect.Slice, reflect.Array, reflect.Map:
		if lower {
			s.MinItems = &n
		} else {
			s.MaxItems = &n
		}
	default:
		f := float64(n)
		if lower {
			s.Minimum = &f
		} else {
			s.Maximum = &f
		}
	}
}

func enumValues(raw string, kind reflect.Kind) []any {
	parts := strings.Fields(raw)
	if len(parts) == 0 {
		return nil
	}
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(p, "'\"")
		switch kind {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if n, err := strconv.ParseInt(p, 10, 64); err == nil {
				out = append(out, n)
				continue
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			if n, err := strconv.ParseUint(p, 10, 64); err == nil {
				out = append(out, n)
				continue
			}
		case reflect.Float32, reflect.Float64:
			if n, err := strconv.ParseFloat(p, 64); err == nil {
				out = append(out, n)
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func parseScalar(raw, typ string) any {
	switch typ {
	case "integer":
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	case "number":
		if n, err := strconv.ParseFloat(raw, 64); err == nil {
			return n
		}
	case "boolean":
		if b, err := strconv.ParseBool(raw); err == nil {
			return b
		}
	}
	return raw
}

func hasValidation(validate, target string) bool {
	for _, rule := range strings.Split(validate, ",") {
		if strings.TrimSpace(rule) == target {
			return true
		}
	}
	return false
}
