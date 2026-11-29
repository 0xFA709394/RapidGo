package httptestx_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/httptestx"
)

func TestHelpers(t *testing.T) {
	type user struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
	}
	store := map[uint]*user{}
	nextID := uint(1)

	ts := httptestx.NewServer(t, func(r *httpx.Router) {
		r.POST("/users", func(c *httpx.Ctx) error {
			var u user
			if err := c.Bind(&u); err != nil {
				return err
			}
			u.ID = nextID
			nextID++
			store[u.ID] = &u
			return c.OK(u)
		})
		r.GET("/users/{id}", func(c *httpx.Ctx) error {
			var id uint
			if _, err := fmt.Sscan(c.Param("id"), &id); err != nil {
				return errorsx.New(errorsx.CodeBadRequest, "bad id")
			}
			u, ok := store[id]
			if !ok {
				return errorsx.New(errorsx.CodeNotFound, "user not found")
			}
			return c.OK(u)
		})
	})

	var created user
	httptestx.PostJSON(t, ts.URL+"/users", user{Name: "bob"}, &created)
	if created.ID != 1 {
		t.Fatalf("id: %d", created.ID)
	}

	var fetched user
	httptestx.GetJSON(t, ts.URL+"/users/1", &fetched)
	if fetched.Name != "bob" {
		t.Fatalf("name: %s", fetched.Name)
	}

	// 404 业务码断言
	resp, env := httptestx.Do(t, http.MethodGet, ts.URL+"/users/999", nil, nil)
	httptestx.AssertCode(t, resp, env, http.StatusNotFound, 40400)
}
