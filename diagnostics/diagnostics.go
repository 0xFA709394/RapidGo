// Package diagnostics 提供受保护的生产诊断端点：pprof、expvar 与运行时信息。
// Authorizer 必填，避免将性能剖析/内存信息暴露给未授权请求。
package diagnostics

import (
	"errors"
	"expvar"
	"fmt"
	"net/http"
	"net/http/pprof"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Authorizer 校验诊断请求；返回 errorsx 错误时按其状态/业务码响应。
type Authorizer func(*http.Request) error

// Options 配置诊断端点。
type Options struct {
	Prefix            string // 默认 /debug
	Authorize         Authorizer
	EnablePprof       bool // 默认 true
	EnableExpvar      bool // 默认 true
	MaxProfileSeconds int  // 默认 30
	StartTime         time.Time
}

// Handler 诊断端点集合。
type Handler struct {
	prefix     string
	authorize  Authorizer
	pprof      bool
	expvar     bool
	maxProfile int
	startTime  time.Time
	registered bool
	mu         sync.Mutex
}

// New 创建诊断端点；Authorizer 必填且至少启用一类端点。
func New(opts Options) (*Handler, error) {
	if opts.Authorize == nil {
		return nil, errors.New("diagnostics: authorizer required")
	}
	prefix := strings.TrimSpace(opts.Prefix)
	if prefix == "" {
		prefix = "/debug"
	}
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return nil, errors.New("diagnostics: invalid prefix")
	}
	if opts.MaxProfileSeconds <= 0 {
		opts.MaxProfileSeconds = 30
	}
	if opts.StartTime.IsZero() {
		opts.StartTime = time.Now()
	}
	return &Handler{
		prefix: prefix, authorize: opts.Authorize,
		pprof: true, expvar: true,
		maxProfile: opts.MaxProfileSeconds, startTime: opts.StartTime,
	}, nil
}

// NewPprof 仅启用 pprof。
func NewPprof(prefix string, authorize Authorizer) (*Handler, error) {
	h, err := New(Options{Prefix: prefix, Authorize: authorize})
	if err != nil {
		return nil, err
	}
	h.expvar = false
	return h, nil
}

// NewExpvar 仅启用 expvar。
func NewExpvar(prefix string, authorize Authorizer) (*Handler, error) {
	h, err := New(Options{Prefix: prefix, Authorize: authorize})
	if err != nil {
		return nil, err
	}
	h.pprof = false
	return h, nil
}

// Prefix 返回挂载前缀。
func (h *Handler) Prefix() string { return h.prefix }

// Register 注册诊断路由；同一 Handler 只能注册一次。
func (h *Handler) Register(router *httpx.Router) error {
	if router == nil {
		return errors.New("diagnostics: router required")
	}
	h.mu.Lock()
	if h.registered {
		h.mu.Unlock()
		return errors.New("diagnostics: already registered")
	}
	h.mu.Unlock()
	for _, route := range router.Routes() {
		if route.Pattern == h.prefix || strings.HasPrefix(route.Pattern, h.prefix+"/") {
			return fmt.Errorf("diagnostics: route %s already exists", route.Pattern)
		}
	}
	group := router.Group(h.prefix, h.authMiddleware)
	if h.pprof {
		group.Handle(http.MethodGet, "/pprof/{path...}", http.HandlerFunc(pprof.Index))
		group.Handle(http.MethodGet, "/pprof/cmdline", http.HandlerFunc(pprof.Cmdline))
		group.Handle(http.MethodGet, "/pprof/profile", http.HandlerFunc(h.profile))
		group.Handle(http.MethodGet, "/pprof/symbol", http.HandlerFunc(pprof.Symbol))
		group.Handle(http.MethodPost, "/pprof/symbol", http.HandlerFunc(pprof.Symbol))
		group.Handle(http.MethodGet, "/pprof/trace", http.HandlerFunc(h.trace))
		for _, name := range []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"} {
			group.Handle(http.MethodGet, "/pprof/"+name, pprof.Handler(name))
		}
	}
	if h.expvar {
		group.Handle(http.MethodGet, "/vars", expvar.Handler())
	}
	group.GET("/info", h.info)
	h.mu.Lock()
	h.registered = true
	h.mu.Unlock()
	return nil
}

func (h *Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h.authorize(r); err != nil {
			e := errorsx.From(err)
			_ = httpx.WriteEnvelope(w, e.HTTPStatus(), e.Code, e.Msg, nil, nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) profile(w http.ResponseWriter, r *http.Request) {
	seconds, err := profileSeconds(r, 30, h.maxProfile)
	if err != nil {
		_ = httpx.WriteEnvelope(w, http.StatusBadRequest, errorsx.CodeBadRequest, err.Error(), nil, nil)
		return
	}
	q := r.URL.Query()
	q.Set("seconds", strconv.Itoa(seconds))
	r.URL.RawQuery = q.Encode()
	pprof.Profile(w, r)
}

func (h *Handler) trace(w http.ResponseWriter, r *http.Request) {
	seconds, err := profileSeconds(r, 1, h.maxProfile)
	if err != nil {
		_ = httpx.WriteEnvelope(w, http.StatusBadRequest, errorsx.CodeBadRequest, err.Error(), nil, nil)
		return
	}
	q := r.URL.Query()
	q.Set("seconds", strconv.Itoa(seconds))
	r.URL.RawQuery = q.Encode()
	pprof.Trace(w, r)
}

func profileSeconds(r *http.Request, defaultValue, max int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("seconds"))
	if raw == "" {
		return defaultValue, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		return 0, errors.New("seconds must be a positive integer")
	}
	if seconds > max {
		return 0, fmt.Errorf("seconds must not exceed %d", max)
	}
	return seconds, nil
}

// Info 是运行时/构建信息。
type Info struct {
	Version       string `json:"version"`
	GoVersion     string `json:"go_version"`
	GOOS          string `json:"goos"`
	GOARCH        string `json:"goarch"`
	Module        string `json:"module,omitempty"`
	Revision      string `json:"revision,omitempty"`
	BuildTime     string `json:"build_time,omitempty"`
	Modified      bool   `json:"modified"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	Goroutines    int    `json:"goroutines"`
	GOMAXPROCS    int    `json:"gomaxprocs"`
	NumCPU        int    `json:"num_cpu"`
	MemAlloc      uint64 `json:"mem_alloc"`
	MemSys        uint64 `json:"mem_sys"`
	HeapInuse     uint64 `json:"heap_inuse"`
	NumGC         uint32 `json:"num_gc"`
}

func (h *Handler) info(c *httpx.Ctx) error {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	info := Info{
		GoVersion: runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		UptimeSeconds: int64(time.Since(h.startTime).Seconds()),
		Goroutines:    runtime.NumGoroutine(), GOMAXPROCS: runtime.GOMAXPROCS(0),
		NumCPU: runtime.NumCPU(), MemAlloc: mem.Alloc, MemSys: mem.Sys,
		HeapInuse: mem.HeapInuse, NumGC: mem.NumGC,
	}
	if build, ok := debug.ReadBuildInfo(); ok {
		info.Version = build.Main.Version
		info.Module = build.Main.Path
		for _, setting := range build.Settings {
			switch setting.Key {
			case "vcs.revision":
				info.Revision = setting.Value
			case "vcs.time":
				info.BuildTime = setting.Value
			case "vcs.modified":
				info.Modified = setting.Value == "true"
			}
		}
	}
	return c.OK(info)
}
