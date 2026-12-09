package httpx_test

import (
	"net/http"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

type strictBindingPayload struct {
	Name    string `json:"name" validate:"required"`
	Profile struct {
		Age int `json:"age"`
	} `json:"profile"`
}

func TestBindWithOptionsRejectsUnknownJSONFields(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/strict", func(c *httpx.Ctx) error {
			var input strictBindingPayload
			if err := c.BindWithOptions(&input, httpx.BindOptions{DisallowUnknownFields: true}); err != nil {
				return err
			}
			return c.OK(input)
		})
		r.POST("/compatible", func(c *httpx.Ctx) error {
			var input strictBindingPayload
			if err := c.Bind(&input); err != nil {
				return err
			}
			return c.OK(input)
		})
	})
	for _, body := range []string{
		`{"name":"alice","unknown":true}`,
		`{"name":"alice","profile":{"age":20,"unknown":true}}`,
		`{"name":"alice"} {"name":"bob"}`,
	} {
		code, _, _ := doJSON(t, http.MethodPost, ts.URL+"/strict", body, map[string]string{"Content-Type": "application/json"})
		if code != http.StatusBadRequest {
			t.Fatalf("strict body %q response = %d, want 400", body, code)
		}
	}
	valid := `{"name":"alice","profile":{"age":20}}`
	code, _, _ := doJSON(t, http.MethodPost, ts.URL+"/strict", valid, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusOK {
		t.Fatalf("valid strict response = %d", code)
	}
	code, _, _ = doJSON(t, http.MethodPost, ts.URL+"/compatible", `{"name":"alice","unknown":true}`, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusOK {
		t.Fatalf("default Bind should retain unknown-field compatibility, got %d", code)
	}
}

func TestBindWithOptionsLimit(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.POST("/limited", func(c *httpx.Ctx) error {
			var input strictBindingPayload
			if err := c.BindWithOptions(&input, httpx.BindOptions{MaxBodyBytes: 16}); err != nil {
				return err
			}
			return c.OK(input)
		})
	})
	code, _, _ := doJSON(t, http.MethodPost, ts.URL+"/limited", `{"name":"alice"}`, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusOK {
		t.Fatalf("small body response = %d", code)
	}
	code, _, _ = doJSON(t, http.MethodPost, ts.URL+"/limited", `{"name":"a much longer name"}`, map[string]string{"Content-Type": "application/json"})
	if code != http.StatusBadRequest {
		t.Fatalf("oversized body response = %d, want 400", code)
	}
}
