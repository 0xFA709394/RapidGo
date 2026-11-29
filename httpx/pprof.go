package httpx

import (
	"net/http"
	"net/http/pprof"
	"strings"
)

// RegisterPprof 在路由上注册 /debug/pprof 系列端点。
// 仅用于内网环境或临时排查，生产环境对外暴露需谨慎（建议由 config.HTTP.PprofEnabled
// 控制并配合内网隔离/网关拦截）。
func RegisterPprof(r *Router, prefix string) {
	prefix = strings.TrimSuffix(prefix, "/")
	r.HandleRaw(http.MethodGet, prefix, http.HandlerFunc(pprof.Index))
	r.HandleRaw(http.MethodGet, prefix+"/cmdline", http.HandlerFunc(pprof.Cmdline))
	r.HandleRaw(http.MethodGet, prefix+"/profile", http.HandlerFunc(pprof.Profile))
	r.HandleRaw(http.MethodGet, prefix+"/symbol", http.HandlerFunc(pprof.Symbol))
	r.HandleRaw(http.MethodGet, prefix+"/trace", http.HandlerFunc(pprof.Trace))
	r.HandleRaw(http.MethodGet, prefix+"/allocs", pprof.Handler("allocs"))
	r.HandleRaw(http.MethodGet, prefix+"/block", pprof.Handler("block"))
	r.HandleRaw(http.MethodGet, prefix+"/goroutine", pprof.Handler("goroutine"))
	r.HandleRaw(http.MethodGet, prefix+"/heap", pprof.Handler("heap"))
	r.HandleRaw(http.MethodGet, prefix+"/mutex", pprof.Handler("mutex"))
	r.HandleRaw(http.MethodGet, prefix+"/threadcreate", pprof.Handler("threadcreate"))
}
