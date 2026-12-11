package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestJWTWithRevoker(t *testing.T) {
	mr := miniredis.RunT(t)
	revoker, err := auth.NewRedisTokenRevoker(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := middleware.SignToken("secret", "test", "user-42", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.JWTWithRevoker("secret", revoker)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/me", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("valid token response = %d", response.Code)
	}
	claims, err := auth.ParseToken("secret", token)
	if err != nil || claims.ID == "" {
		t.Fatalf("claims = %#v, %v", claims, err)
	}
	if err := revoker.Revoke(request.Context(), claims.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token response = %d", response.Code)
	}

	mr.Close()
	otherToken, _ := middleware.SignToken("secret", "test", "user-43", time.Hour)
	request = httptest.NewRequest(http.MethodGet, "/me", nil)
	request.Header.Set("Authorization", "Bearer "+otherToken)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("revoker failure response = %d", response.Code)
	}
}

func TestRevokeCurrentToken(t *testing.T) {
	mr := miniredis.RunT(t)
	revoker, _ := auth.NewRedisTokenRevoker(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	claims := auth.NewClaims("test", "user-42", nil, nil, time.Hour)
	ctx := middleware.WithClaims(t.Context(), claims)
	if err := middleware.RevokeCurrentToken(ctx, revoker); err != nil {
		t.Fatal(err)
	}
	revoked, err := revoker.Revoked(t.Context(), claims.ID)
	if err != nil || !revoked {
		t.Fatalf("Revoked() = %v, %v", revoked, err)
	}
}
