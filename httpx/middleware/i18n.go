package middleware

import (
	"net/http"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/i18n"
)

// I18n 按 Accept-Language 选择文案语言，设置 Content-Language 并注入请求 Context。
func I18n(bundle *i18n.Bundle) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if bundle == nil {
				next.ServeHTTP(w, r)
				return
			}
			locale := bundle.Match(r.Header.Get("Accept-Language"))
			addVary(w.Header(), "Accept-Language")
			w.Header().Set("Content-Language", locale)
			next.ServeHTTP(w, r.WithContext(i18n.WithBundle(r.Context(), bundle, locale)))
		})
	}
}
