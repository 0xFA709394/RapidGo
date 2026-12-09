package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type deadlineWriter struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *deadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

func TestSSEWriteTimeoutRenewsOnEveryWrite(t *testing.T) {
	writer := &deadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	stream, err := newCtx(writer, httptest.NewRequest(http.MethodGet, "/events", nil)).SSE()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SetWriteTimeout(50 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(SSEvent{Data: "message"}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Comment("heartbeat"); err != nil {
		t.Fatal(err)
	}
	if err := stream.Retry(time.Second); err != nil {
		t.Fatal(err)
	}
	if len(writer.deadlines) != 4 {
		t.Fatalf("deadline calls = %d, want setter plus three writes", len(writer.deadlines))
	}
	for i, deadline := range writer.deadlines {
		if deadline.IsZero() {
			t.Fatalf("deadline %d should be set", i)
		}
	}

	if err := stream.SetWriteTimeout(0); err != nil {
		t.Fatal(err)
	}
	if len(writer.deadlines) != 5 || !writer.deadlines[4].IsZero() {
		t.Fatalf("clear deadline calls = %#v", writer.deadlines)
	}
	if err := stream.Comment("after clear"); err != nil {
		t.Fatal(err)
	}
	if len(writer.deadlines) != 5 {
		t.Fatal("writes after clearing timeout should not set another deadline")
	}
	if err := stream.SetWriteTimeout(-time.Second); err == nil {
		t.Fatal("expected negative timeout error")
	}
}

func TestSSEWriteTimeoutUnsupportedWriter(t *testing.T) {
	writer := httptest.NewRecorder()
	stream, err := newCtx(writer, httptest.NewRequest(http.MethodGet, "/events", nil)).SSE()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SetWriteTimeout(time.Second); err == nil {
		t.Fatal("expected unsupported write deadline error")
	}
}
