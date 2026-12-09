package grpcx_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/metrics"
)

const testStreamMethod = "/test.v1.TestService/Watch"

type testStreamService interface {
	Watch(*emptypb.Empty, grpc.ServerStream) error
}

type testStreamImpl struct {
	users       chan string
	block       chan struct{}
	panicOnCall bool
}

func (s *testStreamImpl) Watch(_ *emptypb.Empty, stream grpc.ServerStream) error {
	if s.panicOnCall {
		panic("boom")
	}
	principal, _ := auth.PrincipalFrom(stream.Context())
	if s.users != nil {
		s.users <- principal.UserID
	}
	if s.block != nil {
		<-s.block
	}
	return stream.SendMsg(&emptypb.Empty{})
}

func watchStreamHandler(srv any, stream grpc.ServerStream) error {
	return srv.(testStreamService).Watch(&emptypb.Empty{}, stream)
}

var testStreamServiceDesc = grpc.ServiceDesc{
	ServiceName: "test.v1.TestService",
	HandlerType: (*testStreamService)(nil),
	Streams: []grpc.StreamDesc{{
		StreamName:    "Watch",
		Handler:       watchStreamHandler,
		ServerStreams: true,
	}},
}

func startTestStreamServer(t *testing.T, service testStreamService, interceptors ...grpc.StreamServerInterceptor) []grpc.DialOption {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.ChainStreamInterceptor(interceptors...))
	server.RegisterService(&testStreamServiceDesc, service)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return []grpc.DialOption{grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
		return listener.Dial()
	})}
}

func newTestStreamConnection(t *testing.T, dialOptions []grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	connection, err := grpc.NewClient("passthrough:///bufnet", append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, dialOptions...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection
}

func invokeTestStream(ctx context.Context, connection *grpc.ClientConn) error {
	stream, err := connection.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, testStreamMethod)
	if err != nil {
		return err
	}
	if err := stream.SendMsg(&emptypb.Empty{}); err != nil {
		return err
	}
	return stream.RecvMsg(&emptypb.Empty{})
}

func TestStreamJWTAndAuthorization(t *testing.T) {
	users := make(chan string, 1)
	service := &testStreamImpl{users: users}
	dialOptions := startTestStreamServer(t, service,
		grpcx.NewStreamJWT("secret"),
		grpcx.NewStreamMethodRequire(map[string]auth.Requirement{
			testStreamMethod: {Permissions: []string{"stream:watch"}},
		}),
	)
	connection := newTestStreamConnection(t, dialOptions)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := invokeTestStream(ctx, connection); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing token error = %v", err)
	}
	token, _ := auth.SignToken("secret", auth.NewClaims("test", "watcher", nil, []string{"stream:watch"}, time.Hour))
	if err := invokeTestStream(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token), connection); err != nil {
		t.Fatal(err)
	}
	if user := <-users; user != "watcher" {
		t.Fatalf("stream principal = %q", user)
	}

	readerToken, _ := auth.SignToken("secret", auth.NewClaims("test", "reader", nil, []string{"stream:read"}, time.Hour))
	if err := invokeTestStream(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken), connection); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("reader error = %v", err)
	}
}

func TestStreamAPIKeyAndStaticToken(t *testing.T) {
	authenticator, _ := auth.NewStaticAPIKeys(map[string]auth.Principal{
		"service-secret": {UserID: "billing"},
	})
	users := make(chan string, 1)
	service := &testStreamImpl{users: users}
	dialOptions := startTestStreamServer(t, service, grpcx.NewStreamAPIKey(authenticator))
	connection := newTestStreamConnection(t, dialOptions)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "x-api-key", "service-secret")
	if err := invokeTestStream(ctx, connection); err != nil {
		t.Fatal(err)
	}
	if user := <-users; user != "billing" {
		t.Fatalf("stream API key principal = %q", user)
	}

	staticService := &testStreamImpl{}
	staticDialOptions := startTestStreamServer(t, staticService, grpcx.NewStreamAuth("static-secret"))
	staticConnection := newTestStreamConnection(t, staticDialOptions)
	staticCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer static-secret")
	if err := invokeTestStream(staticCtx, staticConnection); err != nil {
		t.Fatal(err)
	}
}

func TestStreamMetrics(t *testing.T) {
	m := metrics.New("testapp")
	users := make(chan string, 1)
	block := make(chan struct{})
	service := &testStreamImpl{users: users, block: block}
	dialOptions := startTestStreamServer(t, service, grpcx.NewStreamMetrics(m))
	connection := newTestStreamConnection(t, dialOptions)
	done := make(chan error, 1)
	go func() { done <- invokeTestStream(context.Background(), connection) }()
	<-users
	body := scrapeMetrics(m)
	if !strings.Contains(body, "testapp_grpc_streams_active 1") {
		t.Fatalf("active stream metric missing:\n%s", body)
	}
	close(block)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	body = scrapeMetrics(m)
	for _, expected := range []string{
		"testapp_grpc_streams_active 0",
		`testapp_grpc_requests_total{code="OK",method="/test.v1.TestService/Watch"} 1`,
		"testapp_grpc_request_duration_seconds",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("stream metrics missing %q:\n%s", expected, body)
		}
	}
}

func TestStreamMetricsFailure(t *testing.T) {
	m := metrics.New("testapp")
	service := &testStreamImpl{panicOnCall: true}
	dialOptions := startTestStreamServer(t, service, grpcx.NewStreamRecovery(nil), grpcx.NewStreamMetrics(m))
	connection := newTestStreamConnection(t, dialOptions)
	if err := invokeTestStream(context.Background(), connection); status.Code(err) != codes.Internal {
		t.Fatalf("panic error = %v", err)
	}
	body := scrapeMetrics(m)
	if !strings.Contains(body, `testapp_grpc_requests_total{code="Internal",method="/test.v1.TestService/Watch"} 1`) ||
		!strings.Contains(body, "testapp_grpc_streams_active 0") {
		t.Fatalf("failure metrics:\n%s", body)
	}
}

func scrapeMetrics(m *metrics.Metrics) string {
	recorder := httptest.NewRecorder()
	m.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return recorder.Body.String()
}

func TestStreamRecovery(t *testing.T) {
	service := &testStreamImpl{panicOnCall: true}
	dialOptions := startTestStreamServer(t, service, grpcx.NewStreamRecovery(nil))
	connection := newTestStreamConnection(t, dialOptions)
	if err := invokeTestStream(context.Background(), connection); status.Code(err) != codes.Internal {
		t.Fatalf("panic error = %v", err)
	}
}
