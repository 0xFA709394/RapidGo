package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestSecurityEvents(t *testing.T) {
	var events []middleware.SecurityEvent
	r := httpx.NewRouter()
	r.Use(middleware.RequestID(nil))
	r.Use(middleware.SecurityEvents(func(_ context.Context, event middleware.SecurityEvent) {
		events = append(events, event)
	}))
	r.GET("/ok", func(c *httpx.Ctx) error { return c.OK("ok") })
	r.GET("/denied", func(c *httpx.Ctx) error {
		return errorsx.New(errorsx.CodeForbidden, "denied")
	})
	r.GET("/limited", func(c *httpx.Ctx) error {
		return errorsx.New(errorsx.CodeTooManyRequests, "limited")
	})
	ts := httptest.NewServer(r)
	defer ts.Close()

	for _, path := range []string{"/ok", "/denied", "/limited"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Reason != "forbidden" || events[0].Status != http.StatusForbidden {
		t.Fatalf("forbidden event = %+v", events[0])
	}
	if events[1].Reason != "rate_limited" || events[1].Status != http.StatusTooManyRequests {
		t.Fatalf("rate event = %+v", events[1])
	}
	if events[0].RequestID == "" || events[0].ClientIP == "" || events[0].Path != "GET /denied" {
		t.Fatalf("event metadata = %+v", events[0])
	}
}

func TestSecurityEventsCustomStatuses(t *testing.T) {
	var events []middleware.SecurityEvent
	r := httpx.NewRouter()
	r.Use(middleware.SecurityEventsWithOptions(func(_ context.Context, event middleware.SecurityEvent) {
		events = append(events, event)
	}, middleware.SecurityEventOptions{Statuses: map[int]string{http.StatusTeapot: "teapot"}}))
	r.GET("/tea", func(c *httpx.Ctx) error { return c.JSON(http.StatusTeapot, "tea") })
	ts := httptest.NewServer(r)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/tea")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(events) != 1 || events[0].Reason != "teapot" {
		t.Fatalf("events = %+v", events)
	}
}
