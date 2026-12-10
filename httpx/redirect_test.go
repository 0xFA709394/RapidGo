package httpx_test

import (
	"net/http"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

func TestCtxRedirect(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/login", func(c *httpx.Ctx) error {
			return c.Redirect(http.StatusSeeOther, "/orders?created=true")
		})
		r.GET("/bad-status", func(c *httpx.Ctx) error {
			return c.Redirect(http.StatusOK, "/orders")
		})
		r.GET("/bad-location", func(c *httpx.Ctx) error {
			return c.Redirect(http.StatusFound, "/orders\r\nX-Injected: true")
		})
	})
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := noFollow.Post(ts.URL+"/login", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/orders?created=true" {
		t.Fatalf("redirect = %d, Location = %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, path := range []string{"/bad-status", "/bad-location"} {
		code, _, _ := doJSON(t, http.MethodGet, ts.URL+path, "", nil)
		if code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400", path, code)
		}
	}
}
