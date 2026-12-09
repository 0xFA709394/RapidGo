package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestRequireTenantParam(t *testing.T) {
	router := httpx.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant := r.Header.Get("X-Test-Tenant")
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{UserID: "user", TenantID: tenant})))
		})
	})
	router.GET("/tenants/{tenant}/orders", func(c *httpx.Ctx) error {
		return c.OK(map[string]string{"tenant": auth.TenantIDFrom(c.R.Context())})
	}, middleware.RequireTenantParam("tenant"))
	server := httptest.NewServer(router)
	defer server.Close()

	request, _ := http.NewRequest(http.MethodGet, server.URL+"/tenants/tenant-42/orders", nil)
	request.Header.Set("X-Test-Tenant", "tenant-42")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("matching tenant response = %d", response.StatusCode)
	}
	request, _ = http.NewRequest(http.MethodGet, server.URL+"/tenants/other/orders", nil)
	request.Header.Set("X-Test-Tenant", "tenant-42")
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("mismatched tenant response = %d", response.StatusCode)
	}
}

func TestUnaryRequireTenant(t *testing.T) {
	interceptor := grpcx.NewUnaryRequireTenant()
	info := &grpc.UnaryServerInfo{FullMethod: "/tenant.v1.OrderService/List"}
	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }
	if _, err := interceptor(context.Background(), nil, info, handler); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous error = %v", err)
	}
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: "user"})
	if _, err := interceptor(ctx, nil, info, handler); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing tenant error = %v", err)
	}
	ctx = auth.WithPrincipal(context.Background(), auth.Principal{UserID: "user", TenantID: "tenant-42"})
	if _, err := interceptor(ctx, nil, info, handler); err != nil {
		t.Fatalf("valid tenant error = %v", err)
	}
}
