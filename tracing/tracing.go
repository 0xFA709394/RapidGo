// Package tracing 基于 OpenTelemetry 的链路追踪初始化：
// OTLP gRPC 导出 + 按比例采样；未启用时零依赖直通（无任何 span 开销）。
// HTTP/gRPC 的 span 由 contrib 中间件自动生成（otelhttp / otelgrpc）。
package tracing

import (
	"context"
	"fmt"
	"net/http"

	"google.golang.org/grpc"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/rapidgo/rapidgo/config"
)

// Init 初始化全局 TracerProvider（未启用时返回空操作）。
// 返回的 shutdown 函数注册为 App 组件的 Stop（见 rapidgo.NewFuncComponent）。
func Init(_ context.Context, serviceName string, cfg config.Trace) (func(context.Context) error, error) {
	if !cfg.Enabled {
		return func(context.Context) error { return nil }, nil
	}
	ratio := cfg.SampleRatio
	if ratio <= 0 || ratio > 1 {
		ratio = 1.0
	}
	exporterOpts := []otlptracegrpc.Option{
		otlptracegrpc.WithEndpoint(cfg.Endpoint),
	}
	if cfg.Insecure {
		exporterOpts = append(exporterOpts, otlptracegrpc.WithInsecure())
	}
	exporter, err := otlptracegrpc.New(context.Background(), exporterOpts...)
	if err != nil {
		return nil, fmt.Errorf("tracing: create otlp exporter: %w", err)
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(newResource(serviceName)),
		sdktrace.WithSampler(sdktrace.TraceIDRatioBased(ratio)),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	return tp.Shutdown, nil
}

// TracerProvider 返回当前全局 provider（未启用时为 noop）。
func TracerProvider() trace.TracerProvider {
	return otel.GetTracerProvider()
}

// HTTPMiddleware OTel HTTP 中间件（未启用时 otelhttp 直接透传）。
func HTTPMiddleware(tp trace.TracerProvider) func(http.Handler) http.Handler {
	opts := []otelhttp.Option{
		otelhttp.WithSpanNameFormatter(fmtSpanName),
	}
	if tp != nil {
		opts = append(opts, otelhttp.WithTracerProvider(tp))
	}
	return otelhttp.NewMiddleware("http.server", opts...)
}

// GRPCServerHandler OTel gRPC 服务端 stats handler 的 ServerOption
// （未启用时为 noop handler）。
func GRPCServerHandler(tp trace.TracerProvider) grpc.ServerOption {
	opts := []otelgrpc.Option{}
	if tp != nil {
		opts = append(opts, otelgrpc.WithTracerProvider(tp))
	}
	return grpc.StatsHandler(otelgrpc.NewServerHandler(opts...))
}

func fmtSpanName(_ string, r *http.Request) string {
	if p := r.Pattern; p != "" {
		return p
	}
	return r.Method + " " + r.URL.Path
}

func newResource(serviceName string) *resource.Resource {
	return resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(serviceName),
	)
}
