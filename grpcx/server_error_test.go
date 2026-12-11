package grpcx_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/grpcx"
)

type failingListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *failingListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, errors.New("accept failed")
}
func (l *failingListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *failingListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func TestGRPCReportsAsyncServeError(t *testing.T) {
	lis := &failingListener{closed: make(chan struct{})}
	s := grpcx.NewServer(config.GRPC{Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(&discard{}, nil))).
		WithListener(lis)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = lis.Close()
	select {
	case err := <-s.Errors():
		if err == nil {
			t.Fatal("nil serve error")
		}
	case <-time.After(time.Second):
		t.Fatal("serve error not reported")
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("serve goroutine did not stop")
	}
	_ = s.Stop(context.Background())
}

func TestGRPCDoneAfterShutdown(t *testing.T) {
	s := grpcx.NewServer(config.GRPC{Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := s.Done()
	if done == nil {
		t.Fatal("Done() nil after Start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Done() not closed after Stop")
	}
}
