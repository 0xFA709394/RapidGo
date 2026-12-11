package websocket

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func echoServer(t *testing.T, upgrader *Upgrader) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			messageType, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(messageType, data); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func wsURL(srv *httptest.Server) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestUpgradeEchoAndJSON(t *testing.T) {
	srv := echoServer(t, &Upgrader{})
	conn, _, err := Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(TextMessage, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	messageType, data, err := conn.ReadMessage()
	if err != nil || messageType != TextMessage || string(data) != "hello" {
		t.Fatalf("echo = %d %q %v", messageType, data, err)
	}
	if err := conn.WriteJSON(map[string]string{"x": "y"}); err != nil {
		t.Fatal(err)
	}
	var payload map[string]string
	if err := conn.ReadJSON(&payload); err != nil || payload["x"] != "y" {
		t.Fatalf("json = %v %v", payload, err)
	}
}

func TestOriginRejection(t *testing.T) {
	srv := echoServer(t, &Upgrader{})
	header := http.Header{"Origin": []string{"https://evil.example"}}
	if _, _, err := Dial(wsURL(srv), header); err == nil {
		t.Fatal("cross-origin should fail")
	}
	good := http.Header{"Origin": []string{"http://" + strings.TrimPrefix(strings.TrimPrefix(srv.URL, "http://"), "/")}}
	conn, _, err := Dial(wsURL(srv), good)
	if err != nil {
		t.Fatalf("same-origin = %v", err)
	}
	_ = conn.Close()
}

func TestReadLimit(t *testing.T) {
	upgrader := &Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetReadLimit(4)
		if _, _, err := conn.ReadMessage(); err == nil {
			t.Error("expected read limit error")
		}
	}))
	defer srv.Close()
	conn, _, err := Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(TextMessage, []byte("12345")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
}

func TestCloseAndFormat(t *testing.T) {
	srv := echoServer(t, &Upgrader{})
	conn, _, err := Dial(wsURL(srv), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteControl(CloseMessage, FormatCloseMessage(CloseNormalClosure, "bye"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	_, _, err = conn.ReadMessage()
	if err == nil {
		t.Fatalf("close should end connection")
	}
	_ = err
	if !IsUnexpectedCloseError(&CloseError{Code: ClosePolicyViolation}, CloseNormalClosure) {
		t.Fatal("policy close should be unexpected")
	}
	if IsUnexpectedCloseError(&CloseError{Code: CloseNormalClosure}, CloseNormalClosure) {
		t.Fatal("normal close should be expected")
	}
}
