package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSEEventFormatting(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx := newCtx(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))
	stream, err := ctx.SSE()
	if err != nil {
		t.Fatal(err)
	}
	if !recorder.Flushed || recorder.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" ||
		recorder.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("SSE headers = %#v, flushed = %v", recorder.Header(), recorder.Flushed)
	}
	if err := stream.Send(SSEvent{ID: "42", Event: "message", Data: "hello\nworld", Retry: time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(SSEvent{Data: map[string]any{"status": "ok"}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Comment("heartbeat"); err != nil {
		t.Fatal(err)
	}
	if err := stream.Retry(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	body := recorder.Body.String()
	for _, expected := range []string{
		"id: 42\nevent: message\nretry: 1000\ndata: hello\ndata: world\n\n",
		"data: {\"status\":\"ok\"}\n\n",
		": heartbeat\n\n",
		"retry: 2000\n\n",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("SSE body missing %q:\n%s", expected, body)
		}
	}
}

func TestSSEValidatesInputAndContext(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/events", nil)
	stream, err := newCtx(recorder, request).SSE()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(SSEvent{ID: "bad\nid", Data: "data"}); err == nil {
		t.Fatal("expected invalid event ID error")
	}
	if err := stream.Send(SSEvent{Event: "bad\revent", Data: "data"}); err == nil {
		t.Fatal("expected invalid event name error")
	}
	if err := stream.Comment("bad\ncomment"); err == nil {
		t.Fatal("expected invalid comment error")
	}
	if err := stream.Retry(0); err == nil {
		t.Fatal("expected invalid retry error")
	}
	ctx, cancel := context.WithCancel(request.Context())
	cancel()
	stream.ctx = ctx
	if err := stream.Send(SSEvent{Data: "data"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Send() error = %v", err)
	}
}

type noFlushWriter struct {
	header http.Header
}

func (w *noFlushWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *noFlushWriter) WriteHeader(int)                {}
func (w *noFlushWriter) Write(data []byte) (int, error) { return len(data), nil }

func TestSSERequiresFlushSupport(t *testing.T) {
	writer := &noFlushWriter{}
	_, err := newCtx(writer, httptest.NewRequest(http.MethodGet, "/events", nil)).SSE()
	if err == nil {
		t.Fatal("expected unsupported writer error")
	}
}
