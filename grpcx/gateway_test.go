package grpcx_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/httpx"
)

var (
	gatewayFileOnce sync.Once
	gatewayFile     protoreflect.FileDescriptor
)

func gatewayTestFile(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	gatewayFileOnce.Do(func() {
		fileProto := &descriptorpb.FileDescriptorProto{
			Name:    proto.String("grpcx_gateway_test.proto"),
			Package: proto.String("gatewaytest"),
			Syntax:  proto.String("proto3"),
			MessageType: []*descriptorpb.DescriptorProto{
				{
					Name: proto.String("EchoRequest"),
					Field: []*descriptorpb.FieldDescriptorProto{
						{Name: proto.String("message"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), JsonName: proto.String("message")},
						{Name: proto.String("count"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(), JsonName: proto.String("count")},
					},
				},
				{
					Name: proto.String("EchoResponse"),
					Field: []*descriptorpb.FieldDescriptorProto{
						{Name: proto.String("message"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(), JsonName: proto.String("message")},
						{Name: proto.String("count"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum(), JsonName: proto.String("count")},
					},
				},
			},
			Service: []*descriptorpb.ServiceDescriptorProto{{
				Name: proto.String("EchoService"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{Name: proto.String("Echo"), InputType: proto.String(".gatewaytest.EchoRequest"), OutputType: proto.String(".gatewaytest.EchoResponse")},
					{Name: proto.String("Stream"), InputType: proto.String(".gatewaytest.EchoRequest"), OutputType: proto.String(".gatewaytest.EchoResponse"), ServerStreaming: proto.Bool(true)},
				},
			}},
		}
		file, err := protodesc.NewFile(fileProto, protoregistry.GlobalFiles)
		if err != nil {
			t.Fatalf("descriptor: %v", err)
		}
		if err := protoregistry.GlobalFiles.RegisterFile(file); err != nil {
			t.Fatalf("register descriptor: %v", err)
		}
		gatewayFile = file
	})
	return gatewayFile
}

func gatewayTestServer(t *testing.T, file protoreflect.FileDescriptor) (*grpc.ClientConn, <-chan metadata.MD) {
	t.Helper()
	method := file.Services().Get(0).Methods().ByName("Echo")
	metadataCh := make(chan metadata.MD, 4)
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		fullMethod, _ := grpc.MethodFromServerStream(stream)
		if fullMethod != "/gatewaytest.EchoService/Echo" {
			return status.Error(codes.Unimplemented, "unknown method")
		}
		incoming, _ := metadata.FromIncomingContext(stream.Context())
		metadataCh <- incoming.Copy()
		request := dynamicpb.NewMessage(method.Input())
		if err := stream.RecvMsg(request); err != nil {
			return err
		}
		fields := request.Descriptor().Fields()
		message := request.Get(fields.ByName("message")).String()
		if message == "fail" {
			return status.Error(codes.NotFound, "not found")
		}
		response := dynamicpb.NewMessage(method.Output())
		response.Set(response.Descriptor().Fields().ByName("message"), protoreflect.ValueOfString(message))
		response.Set(response.Descriptor().Fields().ByName("count"), request.Get(fields.ByName("count")))
		return stream.SendMsg(response)
	}))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, metadataCh
}

func gatewayRouter(t *testing.T) (*httpx.Router, *grpcx.Gateway, <-chan metadata.MD) {
	t.Helper()
	file := gatewayTestFile(t)
	conn, metadataCh := gatewayTestServer(t, file)
	gateway, err := grpcx.NewGateway(conn, grpcx.WithGatewayForwardHeaders("X-Request-Id", "Authorization"))
	if err != nil {
		t.Fatal(err)
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo/{message}", "gatewaytest.EchoService/Echo"); err != nil {
		t.Fatal(err)
	}
	if err := gateway.Handle(http.MethodPost, "/v1/echo", "gatewaytest.EchoService.Echo"); err != nil {
		t.Fatal(err)
	}
	if err := gateway.Handle(http.MethodPost, "/v1/fail", "gatewaytest.EchoService/Echo"); err != nil {
		t.Fatal(err)
	}
	router := httpx.NewRouter()
	if err := gateway.Register(router); err != nil {
		t.Fatal(err)
	}
	return router, gateway, metadataCh
}

func TestGatewayPathQueryAndMetadata(t *testing.T) {
	router, _, metadataCh := gatewayRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/echo/hello?count=2", nil)
	req.Header.Set("X-Request-Id", "req-1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Message string `json:"message"`
		Count   int32  `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Message != "hello" || payload.Count != 2 {
		t.Fatalf("payload=%+v body=%s err=%v", payload, rec.Body.String(), err)
	}
	select {
	case md := <-metadataCh:
		if got := md.Get("x-request-id"); len(got) != 1 || got[0] != "req-1" {
			t.Fatalf("metadata = %v", md)
		}
	default:
		t.Fatal("metadata not forwarded")
	}
}

func TestGatewayBodyAndErrors(t *testing.T) {
	router, _, _ := gatewayRouter(t)
	request := httptest.NewRequest(http.MethodPost, "/v1/echo", strings.NewReader(`{"message":"body","count":3}`))
	request.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, request)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"message":"body"`) {
		t.Fatalf("body status=%d body=%s", rec.Code, rec.Body.String())
	}

	bad := httptest.NewRequest(http.MethodPost, "/v1/echo", strings.NewReader(`{"unknown":1}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, bad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown body status=%d body=%s", rec.Code, rec.Body.String())
	}

	fail := httptest.NewRequest(http.MethodPost, "/v1/fail", strings.NewReader(`{"message":"fail"}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, fail)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("grpc error status=%d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != 40400 {
		t.Fatalf("error body=%s", rec.Body.String())
	}
}

func TestGatewayEnvelope(t *testing.T) {
	file := gatewayTestFile(t)
	conn, _ := gatewayTestServer(t, file)
	gateway, err := grpcx.NewGateway(conn, grpcx.WithGatewayEnvelope(true))
	if err != nil {
		t.Fatal(err)
	}
	if err := gateway.Handle(http.MethodPost, "/v1/echo", "gatewaytest.EchoService/Echo"); err != nil {
		t.Fatal(err)
	}
	router := httpx.NewRouter()
	if err := gateway.Register(router); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/echo", strings.NewReader(`{"message":"x"}`)))
	var payload struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Code != 0 || !strings.Contains(string(payload.Data), `"message":"x"`) {
		t.Fatalf("envelope = %s, %v", rec.Body.String(), err)
	}
}

func TestGatewayValidation(t *testing.T) {
	file := gatewayTestFile(t)
	conn, _ := gatewayTestServer(t, file)
	if _, err := grpcx.NewGateway(nil); err == nil {
		t.Fatal("nil conn should fail")
	}
	gateway, _ := grpcx.NewGateway(conn)
	if err := gateway.Handle(http.MethodGet, "bad", "gatewaytest.EchoService/Echo"); err == nil {
		t.Fatal("bad path should fail")
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo/{id", "gatewaytest.EchoService/Echo"); err == nil {
		t.Fatal("unclosed param should fail")
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo/{message}/{message}", "gatewaytest.EchoService/Echo"); err == nil {
		t.Fatal("duplicate param should fail")
	}
	if err := gateway.Handle(http.MethodGet, "/v1/stream", "gatewaytest.EchoService/Stream"); err == nil {
		t.Fatal("streaming method should fail")
	}
	if err := gateway.Handle("TRACE", "/v1/echo", "gatewaytest.EchoService/Echo"); err == nil {
		t.Fatal("unsupported method should fail")
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo", "missing.Service/Echo"); err == nil {
		t.Fatal("unknown service should fail")
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo", "gatewaytest.EchoService/Echo"); err != nil {
		t.Fatal(err)
	}
	if err := gateway.Handle(http.MethodGet, "/v1/echo", "gatewaytest.EchoService/Echo"); err == nil {
		t.Fatal("duplicate route should fail")
	}
	router := httpx.NewRouter()
	router.GET("/v1/echo", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := gateway.Register(router); err == nil {
		t.Fatal("existing route should fail")
	}
	if err := gateway.Register(nil); err == nil {
		t.Fatal("nil router should fail")
	}
}

func TestGatewayProtocolMismatch(t *testing.T) {
	// 构造一个没有路由的网关，Register 应拒绝。
	file := gatewayTestFile(t)
	conn, _ := gatewayTestServer(t, file)
	gateway, _ := grpcx.NewGateway(conn)
	if err := gateway.Register(httpx.NewRouter()); err == nil {
		t.Fatal("empty gateway should fail")
	}
}
