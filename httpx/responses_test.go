package httpx_test

import (
	"net/http"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

func TestRESTResponseHelpers(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/users", func(c *httpx.Ctx) error {
			return c.Created("/users/42", map[string]any{"id": 42})
		})
		r.POST("/jobs", func(c *httpx.Ctx) error {
			return c.Accepted(map[string]any{"task_id": "job-42"})
		})
		r.DELETE("/users/42", func(c *httpx.Ctx) error { return c.NoContent() })
		r.POST("/bad-location", func(c *httpx.Ctx) error {
			return c.Created("/users/42\r\nX-Injected: true", nil)
		})
	})
	code, env, header := doJSON(t, http.MethodPost, ts.URL+"/users", "", nil)
	if code != http.StatusCreated || env.Code != errorsx.CodeOK || env.Data["id"] != float64(42) ||
		header.Get("Location") != "/users/42" {
		t.Fatalf("Created response = %d, %#v, %#v", code, env, header)
	}
	code, env, _ = doJSON(t, http.MethodPost, ts.URL+"/jobs", "", nil)
	if code != http.StatusAccepted || env.Data["task_id"] != "job-42" {
		t.Fatalf("Accepted response = %d, %#v", code, env)
	}
	code, _, _ = doJSON(t, http.MethodDelete, ts.URL+"/users/42", "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("NoContent response = %d", code)
	}
	code, _, _ = doJSON(t, http.MethodPost, ts.URL+"/bad-location", "", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("invalid Location response = %d", code)
	}
}
