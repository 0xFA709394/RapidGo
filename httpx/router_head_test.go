package httpx_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

func TestHEADRoutes(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.HEAD("/health", func(c *httpx.Ctx) error { return c.OK(nil) })
		r.Group("/api").HEAD("/health", func(c *httpx.Ctx) error { return c.OK(nil) })
	})
	for _, path := range []string{"/health", "/api/health"} {
		response, err := http.Head(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || len(body) != 0 {
			t.Fatalf("HEAD %s = %d, body = %q", path, response.StatusCode, body)
		}
	}
}
