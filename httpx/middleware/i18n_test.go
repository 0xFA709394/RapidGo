package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/i18n"
)

func TestI18nMiddleware(t *testing.T) {
	bundle, err := i18n.New("en", i18n.Catalog{
		"en":    {"hello": "Hello"},
		"zh-cn": {"hello": "你好"},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.I18n(bundle)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(i18n.T(r.Context(), "hello")))
	}))
	request := httptest.NewRequest(http.MethodGet, "/greeting", nil)
	request.Header.Set("Accept-Language", "zh-CN,en;q=0.5")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Body.String() != "你好" || response.Header().Get("Content-Language") != "zh-cn" || response.Header().Get("Vary") != "Accept-Language" {
		t.Fatalf("response = %q, headers = %#v", response.Body.String(), response.Header())
	}
}
