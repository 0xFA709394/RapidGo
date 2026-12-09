package grpcx_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/grpcx"
)

type shutdownService interface {
	Wait(context.Context, *emptypb.Empty) (*emptypb.Empty, error)
}

type shutdownHandler struct{ started chan struct{} }

func (h *shutdownHandler) Wait(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	close(h.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestGRPCStopTimeoutForcesStopAndReturnsError(t *testing.T) {
	handler := &shutdownHandler{started: make(chan struct{})}
	s := grpcx.NewServer(config.GRPC{Addr: "127.0.0.1:0"}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	s.Register(func(gs *grpc.Server) {
		gs.RegisterService(&grpc.ServiceDesc{
			ServiceName: "test.Shutdown",
			HandlerType: (*shutdownService)(nil),
			Methods: []grpc.MethodDesc{{
				MethodName: "Wait",
				Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
					req := new(emptypb.Empty)
					if err := dec(req); err != nil {
						return nil, err
					}
					if interceptor == nil {
						return srv.(shutdownService).Wait(ctx, req)
					}
					info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/test.Shutdown/Wait"}
					return interceptor(ctx, req, info, func(ctx context.Context, req any) (any, error) {
						return srv.(shutdownService).Wait(ctx, req.(*emptypb.Empty))
					})
				},
			}},
		}, handler)
	})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rpcDone := make(chan error, 1)
	go func() {
		rpcDone <- conn.Invoke(context.Background(), "/test.Shutdown/Wait", &emptypb.Empty{}, &emptypb.Empty{})
	}()
	select {
	case <-handler.started:
	case <-time.After(time.Second):
		t.Fatal("RPC did not reach blocking handler")
	}

	watchCtx, watchCancel := context.WithTimeout(context.Background(), time.Second)
	defer watchCancel()
	watch, err := healthpb.NewHealthClient(conn).Watch(watchCtx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := watch.Recv()
	if err != nil || initial.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("initial health = %v, %v", initial, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	stopDone := make(chan error, 1)
	go func() { stopDone <- s.Stop(ctx) }()
	for {
		update, err := watch.Recv()
		if err != nil {
			t.Fatalf("health Watch before forced stop: %v", err)
		}
		if update.Status == healthpb.HealthCheckResponse_NOT_SERVING {
			break
		}
	}
	if err := <-stopDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() error = %v, want caller deadline", err)
	}
	select {
	case <-rpcDone:
	case <-time.After(time.Second):
		t.Fatal("forced Stop did not cancel blocked RPC")
	}
	secondCtx, secondCancel := context.WithTimeout(context.Background(), time.Second)
	defer secondCancel()
	if err := s.Stop(secondCtx); err != nil {
		t.Fatalf("repeated Stop() = %v", err)
	}
}
