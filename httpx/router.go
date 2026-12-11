package httpx

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/logx"
)

// Router 基于 http.ServeMux 的路由器，支持全局中间件、路由分组与
// Go 1.22 增强路由模式（"GET /users/{id}"）。
type Router struct {
	mux *http.ServeMux
	gm  []Middleware // 全局中间件
	log *slog.Logger // 处理器错误日志（NewServer 时注入）

	mu     sync.RWMutex
	routes []RouteInfo
}

// RouteInfo 描述一条已注册的路由（方法 + ServeMux 路径模式）。
type RouteInfo struct {
	Method  string
	Pattern string
}

// NewRouter 创建路由器。
func NewRouter() *Router {
	return &Router{mux: http.NewServeMux(), log: slog.Default()}
}

// Routes 返回当前已注册路由的快照，供文档生成、路由清单等只读场景使用。
// 注册顺序保留；返回切片可安全修改，不影响路由器本身。
func (r *Router) Routes() []RouteInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RouteInfo, len(r.routes))
	copy(out, r.routes)
	return out
}

func (r *Router) addRoute(method, pattern string) {
	r.mu.Lock()
	r.routes = append(r.routes, RouteInfo{Method: method, Pattern: pattern})
	r.mu.Unlock()
}

// SetLogger 设置处理器错误日志 logger（由 Server 注入）。
func (r *Router) SetLogger(l *slog.Logger) {
	if l != nil {
		r.log = l
	}
}

// Use 注册全局中间件（对包括 404/405 在内的所有请求生效）。
func (r *Router) Use(mws ...Middleware) { r.gm = append(r.gm, mws...) }

// Group 创建路由分组。
func (r *Router) Group(prefix string, mws ...Middleware) *Group {
	return &Group{r: r, prefix: normalizePrefix(prefix), mws: mws}
}

// ServeHTTP 应用全局中间件后交给 ServeMux。
// 注意：全局中间件只在此处应用一次；路由级链（handle/wrapRaw）
// 不再叠加 r.gm，否则中间件会被双重包裹（曾导致 Timeout 响应互抢）。
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var h http.Handler = r.mux
	for i := len(r.gm) - 1; i >= 0; i-- {
		h = r.gm[i](h)
	}
	h.ServeHTTP(w, req)
}

// ---- 顶层便捷方法（无分组）----

func (r *Router) GET(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodGet, p, h, nil, mws)
}
func (r *Router) HEAD(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodHead, p, h, nil, mws)
}
func (r *Router) POST(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodPost, p, h, nil, mws)
}
func (r *Router) PUT(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodPut, p, h, nil, mws)
}
func (r *Router) PATCH(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodPatch, p, h, nil, mws)
}
func (r *Router) DELETE(p string, h HandlerFunc, mws ...Middleware) {
	r.handle(http.MethodDelete, p, h, nil, mws)
}

// HandleFileServer 注册静态文件服务（挂载于 path 前缀下）。
func (r *Router) HandleFileServer(path, dir string) {
	r.HandleFileServerWithCache(path, dir, "")
}

// HandleFileServerWithCache 注册静态文件服务并设置 Cache-Control。
func (r *Router) HandleFileServerWithCache(path, dir, cacheControl string) {
	if path == "" || dir == "" {
		return
	}
	var root http.FileSystem = http.Dir(dir)
	if opened, err := os.OpenRoot(dir); err == nil {
		root = rootFS{root: opened}
	}
	fs := http.FileServer(noListingFS{fs: root})
	handler := http.StripPrefix(strings.TrimSuffix(path, "/"), fs)
	if cacheControl != "" {
		inner := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Cache-Control", cacheControl)
			inner.ServeHTTP(w, req)
		})
	}
	// GET 模式同时匹配 HEAD；单独注册 HEAD / 会与更具体的 GET 路由冲突。
	r.mux.Handle(http.MethodGet+" "+path, handler)
	r.addRoute(http.MethodGet, path)
}

type rootFS struct{ root *os.Root }

func (r rootFS) Open(name string) (http.File, error) {
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		name = "."
	}
	return r.root.Open(name)
}

type noListingFS struct{ fs http.FileSystem }

func (n noListingFS) Open(name string) (http.File, error) {
	for _, segment := range strings.Split(name, "/") {
		if strings.HasPrefix(segment, ".") {
			return nil, os.ErrNotExist
		}
	}
	file, err := n.fs.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		index, err := n.fs.Open(strings.TrimSuffix(name, "/") + "/index.html")
		if err != nil {
			_ = file.Close()
			return nil, os.ErrNotExist
		}
		_ = index.Close()
	}
	return file, nil
}

func (r *Router) handle(method, path string, h HandlerFunc, g *Group, extra []Middleware) {
	full := joinPath(groupPrefix(g), path)
	var chain []Middleware
	if g != nil {
		chain = append(chain, g.mws...)
	}
	chain = append(chain, extra...)
	r.mux.HandleFunc(method+" "+full, adapt(h, chain, r.log))
	r.addRoute(method, full)
}

// adapt 将框架 HandlerFunc 与中间件链转换为标准 http.HandlerFunc；
// 处理器返回错误时按级别记录日志（>=500 error、其余 warn），携带请求上下文。
func adapt(h HandlerFunc, chain []Middleware, log *slog.Logger) http.HandlerFunc {
	var base http.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		c := newCtx(w, req)
		if err := h(c); err != nil {
			if !c.wrote {
				WriteError(w, err, &c.wrote)
			}
			e := errorsx.From(err)
			l := logx.FromContext(req.Context())
			if e.HTTPStatus() >= 500 {
				l.Error("handler error",
					"method", req.Method, "path", req.Pattern,
					"status", e.HTTPStatus(), "code", e.Code, "msg", e.Msg,
					"cause", e.Unwrap())
			} else {
				l.Warn("handler error",
					"method", req.Method, "path", req.Pattern,
					"status", e.HTTPStatus(), "code", e.Code, "msg", e.Msg)
			}
		} else if !c.wrote {
			_ = c.OK(nil)
		}
	})
	for i := len(chain) - 1; i >= 0; i-- {
		base = chain[i](base)
	}
	return base.ServeHTTP
}

// ---- Group ----

// Group 路由分组：共享前缀与中间件，可嵌套。
type Group struct {
	r      *Router
	prefix string
	mws    []Middleware
}

// Group 嵌套分组：新分组的中间件叠加在父分组之后。
func (g *Group) Group(prefix string, mws ...Middleware) *Group {
	return &Group{
		r:      g.r,
		prefix: joinPath(g.prefix, prefix),
		mws:    append(append([]Middleware{}, g.mws...), mws...),
	}
}

func (g *Group) GET(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodGet, p, h, g, mws)
}
func (g *Group) HEAD(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodHead, p, h, g, mws)
}
func (g *Group) POST(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodPost, p, h, g, mws)
}
func (g *Group) PUT(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodPut, p, h, g, mws)
}
func (g *Group) PATCH(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodPatch, p, h, g, mws)
}
func (g *Group) DELETE(p string, h HandlerFunc, mws ...Middleware) {
	g.r.handle(http.MethodDelete, p, h, g, mws)
}

// Handle 注册非 JSON 场景的原始 http.Handler（如 WebSocket 升级端点）。
func (g *Group) Handle(method, p string, h http.Handler) {
	full := joinPath(groupPrefix(g), p)
	g.r.mux.Handle(method+" "+full, wrapRaw(h, g))
	g.r.addRoute(method, full)
}

// HandleRaw 在顶层注册原始 http.Handler。
func (r *Router) HandleRaw(method, p string, h http.Handler) {
	full := joinPath("", p)
	r.mux.Handle(method+" "+full, wrapRaw(h, nil))
	r.addRoute(method, full)
}

func wrapRaw(h http.Handler, g *Group) http.Handler {
	var chain []Middleware
	if g != nil {
		chain = append(chain, g.mws...)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		h = chain[i](h)
	}
	return h
}

// ---- 路径工具 ----

func normalizePrefix(p string) string {
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return strings.TrimSuffix(p, "/")
}

func joinPath(a, b string) string {
	a = normalizePrefix(a)
	b = strings.TrimSuffix(strings.TrimPrefix(b, "/"), "/")
	if b == "" {
		if a == "" {
			return "/"
		}
		return a
	}
	if a == "" {
		return "/" + b
	}
	return a + "/" + b
}

func groupPrefix(g *Group) string {
	if g == nil {
		return ""
	}
	return g.prefix
}
