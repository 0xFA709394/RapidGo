package grpcx_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/rapidgo/rapidgo/grpcx"
)

type clientHealthServer struct {
	grpc_health_v1.UnimplementedHealthServer
	calls    atomic.Int32
	failures int32
}

func (s *clientHealthServer) Check(context.Context, *grpc_health_v1.HealthCheckRequest) (*grpc_health_v1.HealthCheckResponse, error) {
	if s.calls.Add(1) <= s.failures {
		return nil, status.Error(codes.Unavailable, "starting")
	}
	return &grpc_health_v1.HealthCheckResponse{Status: grpc_health_v1.HealthCheckResponse_SERVING}, nil
}

func (s *clientHealthServer) Watch(_ *grpc_health_v1.HealthCheckRequest, stream grpc_health_v1.Health_WatchServer) error {
	return stream.Send(&grpc_health_v1.HealthCheckResponse{Status: grpc_health_v1.HealthCheckResponse_SERVING})
}

func startClientHealthServer(t *testing.T, service grpc_health_v1.HealthServer, interceptor grpc.UnaryServerInterceptor, extra ...grpc.ServerOption) []grpc.DialOption {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	options := []grpc.ServerOption{}
	if interceptor != nil {
		options = append(options, grpc.ChainUnaryInterceptor(interceptor))
	}
	options = append(options, extra...)
	server := grpc.NewServer(options...)
	grpc_health_v1.RegisterHealthServer(server, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return []grpc.DialOption{grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
		return listener.Dial()
	})}
}

func TestClientMetadataForUnaryAndStream(t *testing.T) {
	metadataSeen := make(chan metadata.MD, 1)
	interceptor := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		metadataSeen <- md.Copy()
		return handler(ctx, req)
	}
	streamMetadataSeen := make(chan metadata.MD, 1)
	streamInterceptor := func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		md, _ := metadata.FromIncomingContext(stream.Context())
		streamMetadataSeen <- md.Copy()
		return handler(srv, stream)
	}
	service := &clientHealthServer{}
	dialOptions := startClientHealthServer(t, service, interceptor, grpc.ChainStreamInterceptor(streamInterceptor))
	connection, err := grpcx.NewClient("passthrough:///bufnet", grpcx.ClientOptions{
		Insecure:    true,
		BearerToken: "user-token",
		APIKey:      "service-key",
		Retry:       grpcx.ClientRetryOptions{MaxAttempts: 1},
		DialOptions: dialOptions,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	client := grpc_health_v1.NewHealthClient(connection)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	md := <-metadataSeen
	if md.Get("authorization")[0] != "Bearer user-token" || md.Get("x-api-key")[0] != "service-key" {
		t.Fatalf("metadata = %#v", md)
	}
	stream, err := client.Watch(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	streamMD := <-streamMetadataSeen
	if streamMD.Get("authorization")[0] != "Bearer user-token" || streamMD.Get("x-api-key")[0] != "service-key" {
		t.Fatalf("stream metadata = %#v", streamMD)
	}
}

func TestClientRetriesOnlyIdempotentMethods(t *testing.T) {
	method := "/grpc.health.v1.Health/Check"
	service := &clientHealthServer{failures: 2}
	dialOptions := startClientHealthServer(t, service, nil)
	connection, err := grpcx.NewClient("passthrough:///bufnet", grpcx.ClientOptions{
		Insecure: true,
		Retry: grpcx.ClientRetryOptions{
			MaxAttempts:       3,
			InitialBackoff:    time.Millisecond,
			MaxBackoff:        2 * time.Millisecond,
			IdempotentMethods: map[string]bool{method: true},
		},
		DialOptions: dialOptions,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	client := grpc_health_v1.NewHealthClient(connection)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	response, err := client.Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil || response.Status != grpc_health_v1.HealthCheckResponse_SERVING || service.calls.Load() != 3 {
		t.Fatalf("Check() = %#v, %v, calls = %d", response, err, service.calls.Load())
	}
}

func TestClientDoesNotRetryUnknownMethod(t *testing.T) {
	service := &clientHealthServer{failures: 1}
	dialOptions := startClientHealthServer(t, service, nil)
	connection, err := grpcx.NewClient("passthrough:///bufnet", grpcx.ClientOptions{
		Insecure:    true,
		Retry:       grpcx.ClientRetryOptions{MaxAttempts: 3, InitialBackoff: time.Millisecond},
		DialOptions: dialOptions,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	client := grpc_health_v1.NewHealthClient(connection)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = client.Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if status.Code(err) != codes.Unavailable || service.calls.Load() != 1 {
		t.Fatalf("Check() error = %v, calls = %d", err, service.calls.Load())
	}
}

func TestNewClientValidatesTransport(t *testing.T) {
	if _, err := grpcx.NewClient("", grpcx.ClientOptions{Insecure: true}); err == nil {
		t.Fatal("expected target error")
	}
	if _, err := grpcx.NewClient("localhost:9090", grpcx.ClientOptions{}); err == nil {
		t.Fatal("expected missing credentials error")
	}
	if _, err := grpcx.NewClient("localhost:9090", grpcx.ClientOptions{
		Insecure: true,
		Retry:    grpcx.ClientRetryOptions{MaxAttempts: -1},
	}); err == nil {
		t.Fatal("expected retry option error")
	}
}
