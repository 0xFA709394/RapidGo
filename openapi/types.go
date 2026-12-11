// Package openapi 从 httpx.Router 已注册路由生成 OpenAPI 3.0 文档，
// 并提供 JSON 规范端点与 Swagger UI 页面，便于接口联调与对外交付。
//
// 典型用法（在全部路由注册完成后调用）：
//
//	b := openapi.New(openapi.Config{Title: "Demo API", Version: "1.0.0"})
//	b.Operation(http.MethodGet, "/api/v1/users/{id}", openapi.Operation{
//		Summary: "查询用户",
//		Tags:    []string{"users"},
//		Responses: map[string]openapi.Response{
//			"200": openapi.ResponseJSON("OK", b.Schema(User{})),
//		},
//	})
//	if err := b.Mount(router); err != nil { ... }
//
// 未显式标注的路由默认不进入文档；Config.IncludeUndocumented 可让全部
// 已注册路由自动出现在文档中，路径参数会自动补齐。
package openapi

// Spec 是 OpenAPI 3.0 文档根对象。
type Spec struct {
	OpenAPI      string                `json:"openapi"`
	Info         Info                  `json:"info"`
	Servers      []Server              `json:"servers,omitempty"`
	Paths        map[string]*PathItem  `json:"paths"`
	Components   *Components           `json:"components,omitempty"`
	Security     []SecurityRequirement `json:"security,omitempty"`
	Tags         []Tag                 `json:"tags,omitempty"`
	ExternalDocs *ExternalDocs         `json:"externalDocs,omitempty"`
}

// Info 文档元信息。
type Info struct {
	Title          string   `json:"title"`
	Description    string   `json:"description,omitempty"`
	TermsOfService string   `json:"termsOfService,omitempty"`
	Contact        *Contact `json:"contact,omitempty"`
	License        *License `json:"license,omitempty"`
	Version        string   `json:"version"`
}

// Contact 联系人信息。
type Contact struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

// License 许可证信息。
type License struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// Server 服务地址。
type Server struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

// Tag 文档级标签。
type Tag struct {
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	ExternalDocs *ExternalDocs `json:"externalDocs,omitempty"`
}

// ExternalDocs 外部文档链接。
type ExternalDocs struct {
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
}

// PathItem 同一路径下的各 HTTP 方法。
type PathItem struct {
	Ref         string      `json:"$ref,omitempty"`
	Summary     string      `json:"summary,omitempty"`
	Description string      `json:"description,omitempty"`
	Parameters  []Parameter `json:"parameters,omitempty"`
	Get         *Operation  `json:"get,omitempty"`
	Put         *Operation  `json:"put,omitempty"`
	Post        *Operation  `json:"post,omitempty"`
	Delete      *Operation  `json:"delete,omitempty"`
	Options     *Operation  `json:"options,omitempty"`
	Head        *Operation  `json:"head,omitempty"`
	Patch       *Operation  `json:"patch,omitempty"`
	Trace       *Operation  `json:"trace,omitempty"`
}

// Operation 单个接口操作。
type Operation struct {
	Tags        []string              `json:"tags,omitempty"`
	Summary     string                `json:"summary,omitempty"`
	Description string                `json:"description,omitempty"`
	OperationID string                `json:"operationId,omitempty"`
	Parameters  []Parameter           `json:"parameters,omitempty"`
	RequestBody *RequestBody          `json:"requestBody,omitempty"`
	Responses   map[string]Response   `json:"responses"`
	Deprecated  bool                  `json:"deprecated,omitempty"`
	Security    []SecurityRequirement `json:"security,omitempty"`

	// Hidden 为 true 时该操作不写入文档（例如内部管理接口）。
	Hidden bool `json:"-"`
}

// Parameter 请求参数（path/query/header/cookie）。
type Parameter struct {
	Name            string  `json:"name"`
	In              string  `json:"in"`
	Description     string  `json:"description,omitempty"`
	Required        bool    `json:"required,omitempty"`
	Deprecated      bool    `json:"deprecated,omitempty"`
	AllowEmptyValue bool    `json:"allowEmptyValue,omitempty"`
	Style           string  `json:"style,omitempty"`
	Schema          *Schema `json:"schema,omitempty"`
	Example         any     `json:"example,omitempty"`
}

// RequestBody 请求体。
type RequestBody struct {
	Description string               `json:"description,omitempty"`
	Required    bool                 `json:"required,omitempty"`
	Content     map[string]MediaType `json:"content"`
}

// MediaType 媒体类型与对应 Schema。
type MediaType struct {
	Schema  *Schema `json:"schema,omitempty"`
	Example any     `json:"example,omitempty"`
}

// Response 响应定义。
type Response struct {
	Description string               `json:"description"`
	Headers     map[string]Header    `json:"headers,omitempty"`
	Content     map[string]MediaType `json:"content,omitempty"`
}

// Header 响应头定义。
type Header struct {
	Description string  `json:"description,omitempty"`
	Schema      *Schema `json:"schema,omitempty"`
}

// Components 可复用组件集合。
type Components struct {
	Schemas         map[string]*Schema         `json:"schemas,omitempty"`
	SecuritySchemes map[string]*SecurityScheme `json:"securitySchemes,omitempty"`
}

// SecurityScheme 安全方案（http/apiKey/oauth2/openIdConnect）。
type SecurityScheme struct {
	Type             string `json:"type"`
	Scheme           string `json:"scheme,omitempty"`
	BearerFormat     string `json:"bearerFormat,omitempty"`
	In               string `json:"in,omitempty"`
	Name             string `json:"name,omitempty"`
	Description      string `json:"description,omitempty"`
	Flows            any    `json:"flows,omitempty"`
	OpenIDConnectURL string `json:"openIdConnectUrl,omitempty"`
}

// SecurityRequirement 安全需求，键为 Components.SecuritySchemes 中的名称。
type SecurityRequirement map[string][]string

// ---- 常用构造函数 ----

// PathParam 构造必填的字符串路径参数。
func PathParam(name string) Parameter {
	return Parameter{Name: name, In: "path", Required: true, Schema: String()}
}

// PathParamWith 构造带描述的路径参数。
func PathParamWith(name, description string, schema *Schema) Parameter {
	if schema == nil {
		schema = String()
	}
	return Parameter{Name: name, In: "path", Required: true, Description: description, Schema: schema}
}

// QueryParam 构造查询参数。
func QueryParam(name string, schema *Schema) Parameter {
	return Parameter{Name: name, In: "query", Schema: schema}
}

// QueryParamWith 构造带描述的查询参数。
func QueryParamWith(name, description string, schema *Schema) Parameter {
	return Parameter{Name: name, In: "query", Description: description, Schema: schema}
}

// HeaderParam 构造请求头参数。
func HeaderParam(name, description string, schema *Schema) Parameter {
	return Parameter{Name: name, In: "header", Description: description, Schema: schema}
}

// CookieParam 构造 Cookie 参数。
func CookieParam(name, description string, schema *Schema) Parameter {
	return Parameter{Name: name, In: "cookie", Description: description, Schema: schema}
}

// JSONRequest 构造 application/json 请求体。
func JSONRequest(schema *Schema, required bool) *RequestBody {
	return &RequestBody{
		Required: required,
		Content:  map[string]MediaType{"application/json": {Schema: schema}},
	}
}

// JSONRequestWith 构造带描述的 JSON 请求体。
func JSONRequestWith(description string, schema *Schema, required bool) *RequestBody {
	return &RequestBody{
		Description: description,
		Required:    required,
		Content:     map[string]MediaType{"application/json": {Schema: schema}},
	}
}

// ResponseJSON 构造 application/json 响应。
func ResponseJSON(description string, schema *Schema) Response {
	return Response{
		Description: description,
		Content:     map[string]MediaType{"application/json": {Schema: schema}},
	}
}

// ResponseEmpty 构造无响应体响应（204/304 等）。
func ResponseEmpty(description string) Response {
	return Response{Description: description}
}

// ResponseError 构造统一错误响应：{"code":1001,"msg":"...","data":null}。
func ResponseError(description string) Response {
	return ResponseJSON(description, &Schema{
		Type: "object",
		Properties: map[string]*Schema{
			"code": {Type: "integer"},
			"msg":  {Type: "string"},
			"data": {},
		},
		Required: []string{"code", "msg"},
	})
}

// BearerAuth 构造 HTTP Bearer 安全方案。
func BearerAuth(description string) SecurityScheme {
	return SecurityScheme{Type: "http", Scheme: "bearer", Description: description}
}

// APIKeyAuth 构造请求头 API Key 安全方案。
func APIKeyAuth(header, description string) SecurityScheme {
	return SecurityScheme{Type: "apiKey", In: "header", Name: header, Description: description}
}
