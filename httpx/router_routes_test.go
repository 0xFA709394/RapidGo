package httpx

import (
	"net/http"
	"testing"
)

func TestRouterRoutes(t *testing.T) {
	r := NewRouter()
	r.GET("/healthz", func(*Ctx) error { return nil })
	api := r.Group("/api/v1")
	api.POST("/users", func(*Ctx) error { return nil })
	api.GET("/users/{id}", func(*Ctx) error { return nil })
	r.HandleRaw(http.MethodGet, "/raw", http.NotFoundHandler())
	r.HandleFileServer("/static/", t.TempDir())

	routes := r.Routes()
	want := []RouteInfo{
		{http.MethodGet, "/healthz"},
		{http.MethodPost, "/api/v1/users"},
		{http.MethodGet, "/api/v1/users/{id}"},
		{http.MethodGet, "/raw"},
		{http.MethodGet, "/static/"},
	}
	if len(routes) != len(want) {
		t.Fatalf("routes = %#v, want %#v", routes, want)
	}
	for i := range want {
		if routes[i] != want[i] {
			t.Fatalf("route[%d] = %#v, want %#v", i, routes[i], want[i])
		}
	}

	// 返回值是快照，调用方修改不影响路由器。
	routes[0].Pattern = "/changed"
	if got := r.Routes()[0].Pattern; got != "/healthz" {
		t.Fatalf("mutating snapshot changed router: %s", got)
	}

	// 空路由器返回空切片而非 nil，便于直接序列化。
	empty := NewRouter().Routes()
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty routes = %#v", empty)
	}
}
