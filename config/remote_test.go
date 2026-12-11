package config

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type remoteConfigServer struct {
	mu       sync.Mutex
	body     string
	etag     string
	requests int
	notMod   int
	auth     string
}

func newRemoteConfigServer(body, etag string) (*remoteConfigServer, *httptest.Server) {
	state := &remoteConfigServer{body: body, etag: etag}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.requests++
		state.auth = r.Header.Get("Authorization")
		if state.etag != "" && r.Header.Get("If-None-Match") == state.etag {
			state.notMod++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if state.etag != "" {
			w.Header().Set("ETag", state.etag)
		}
		_, _ = w.Write([]byte(state.body))
	}))
	return state, srv
}

func (s *remoteConfigServer) set(body, etag string) {
	s.mu.Lock()
	s.body, s.etag = body, etag
	s.mu.Unlock()
}

func (s *remoteConfigServer) stats() (requests, notModified int, auth string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests, s.notMod, s.auth
}

func remoteYAML(name string) string {
	return "app:\n  name: " + name + "\n  env: dev\nlog:\n  level: info\n"
}

func TestRemoteInitialAndReload(t *testing.T) {
	state, srv := newRemoteConfigServer(remoteYAML("remote-app"), `"v1"`)
	defer srv.Close()
	remote, err := NewRemote(srv.URL, WithRemoteHeaders(map[string]string{"Authorization": "Bearer token"}))
	if err != nil {
		t.Fatal(err)
	}
	if remote.Get().App.Name != "remote-app" {
		t.Fatalf("initial = %+v", remote.Get().App)
	}
	if _, _, auth := state.stats(); auth != "Bearer token" {
		t.Fatalf("auth = %q", auth)
	}

	updates := make(chan string, 4)
	remote.Subscribe(func(cfg *Config) { updates <- cfg.App.Name })
	state.set(remoteYAML("remote-v2"), `"v2"`)
	if err := remote.Reload(); err != nil {
		t.Fatal(err)
	}
	if remote.Get().App.Name != "remote-v2" {
		t.Fatalf("reload = %+v", remote.Get().App)
	}
	select {
	case name := <-updates:
		if name != "remote-v2" {
			t.Fatalf("subscriber = %q", name)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber not called")
	}
	// 304 不触发回调。
	if err := remote.Reload(); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-updates:
		t.Fatalf("unexpected callback %q", name)
	case <-time.After(20 * time.Millisecond):
	}
	if _, notMod, _ := state.stats(); notMod == 0 {
		t.Fatal("expected 304 conditional request")
	}
}

func TestRemoteStartStop(t *testing.T) {
	state, srv := newRemoteConfigServer(remoteYAML("remote-app"), `"v1"`)
	defer srv.Close()
	remote, err := NewRemote(srv.URL, WithRemoteInterval(10*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	updates := make(chan string, 8)
	remote.Subscribe(func(cfg *Config) { updates <- cfg.App.Name })
	if err := remote.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-updates: // Start 通知当前配置
	case <-time.After(time.Second):
		t.Fatal("start callback missing")
	}
	if err := remote.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
	state.set(remoteYAML("remote-next"), `"v2"`)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case name := <-updates:
			if name == "remote-next" {
				if err := remote.Stop(context.Background()); err != nil {
					t.Fatal(err)
				}
				if err := remote.Stop(context.Background()); err != nil {
					t.Fatal(err)
				}
				return
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatal("poll did not pick up new config")
}

func TestRemoteFailuresKeepOldConfig(t *testing.T) {
	state, srv := newRemoteConfigServer(remoteYAML("remote-app"), `"v1"`)
	defer srv.Close()
	remote, err := NewRemote(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	state.set("invalid: [yaml", `"bad"`)
	if err := remote.Reload(); err == nil {
		t.Fatal("invalid yaml should fail")
	}
	if remote.Get().App.Name != "remote-app" {
		t.Fatalf("old config lost: %+v", remote.Get().App)
	}
	if _, err := NewRemote("http://127.0.0.1:1/config"); err == nil {
		t.Fatal("unreachable endpoint should fail")
	}
}

func TestRemoteStatusErrorAndLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	if _, err := NewRemote(srv.URL); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("status error = %v", err)
	}

	large := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(remoteYAML("too-large")))
	}))
	defer large.Close()
	if _, err := NewRemote(large.URL, WithRemoteMaxBodyBytes(10)); err == nil {
		t.Fatal("body limit should fail")
	}
}

func TestRemoteValidation(t *testing.T) {
	for _, endpoint := range []string{"", "ftp://x", "not a url"} {
		if _, err := NewRemote(endpoint); err == nil {
			t.Fatalf("endpoint %q should fail", endpoint)
		}
	}
}

func TestRemoteTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = fmt.Fprint(w, remoteYAML("slow"))
	}))
	defer srv.Close()
	if _, err := NewRemote(srv.URL, WithRemoteTimeout(20*time.Millisecond)); err == nil {
		t.Fatal("timeout should fail")
	}
}
