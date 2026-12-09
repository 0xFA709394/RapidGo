// Package metrics 基于 Prometheus 的应用指标：
// HTTP/gRPC 请求计数与延迟直方图、WebSocket 在线连接数、Go 运行时与进程指标。
// 通过 httpx /metrics 端点暴露（/metrics 由 httpx.Server 按 config.HTTP.MetricsEnabled 挂载）。
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics 应用指标集合。
type Metrics struct {
	reg *prometheus.Registry

	HTTPRequests      *prometheus.CounterVec   // labels: method, route, status
	HTTPDuration      *prometheus.HistogramVec // labels: method, route
	GRPCRequests      *prometheus.CounterVec   // labels: method, code
	GRPCDuration      *prometheus.HistogramVec // labels: method
	GRPCActiveStreams prometheus.Gauge
	WSConns           prometheus.Gauge
}

// New 创建指标集合。namespace 一般取应用名（小写字母/数字/下划线）。
func New(namespace string) *Metrics {
	if namespace == "" {
		namespace = "app"
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	m := &Metrics{reg: reg}

	m.HTTPRequests = prometheus.NewCounterVec(
		prometheus.CounterOpts{Namespace: namespace, Name: "http_requests_total",
			Help: "HTTP requests by method, route pattern and status."},
		[]string{"method", "route", "status"})
	m.HTTPDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{Namespace: namespace, Name: "http_request_duration_seconds",
			Help:    "HTTP request latency by method and route pattern.",
			Buckets: prometheus.DefBuckets},
		[]string{"method", "route"})
	m.GRPCRequests = prometheus.NewCounterVec(
		prometheus.CounterOpts{Namespace: namespace, Name: "grpc_requests_total",
			Help: "gRPC requests by method and status code."},
		[]string{"method", "code"})
	m.GRPCDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{Namespace: namespace, Name: "grpc_request_duration_seconds",
			Help:    "gRPC request latency by method.",
			Buckets: prometheus.DefBuckets},
		[]string{"method"})
	m.GRPCActiveStreams = prometheus.NewGauge(
		prometheus.GaugeOpts{Namespace: namespace, Name: "grpc_streams_active",
			Help: "Current active gRPC server streams."})
	m.WSConns = prometheus.NewGauge(
		prometheus.GaugeOpts{Namespace: namespace, Name: "ws_connections",
			Help: "Current WebSocket connections."})

	reg.MustRegister(m.HTTPRequests, m.HTTPDuration, m.GRPCRequests, m.GRPCDuration, m.GRPCActiveStreams, m.WSConns)
	return m
}

// RecordHTTP 记录一次 HTTP 请求。
func (m *Metrics) RecordHTTP(method, route, status string, d time.Duration) {
	if route == "" {
		route = "unmatched"
	}
	m.HTTPRequests.WithLabelValues(method, route, status).Inc()
	m.HTTPDuration.WithLabelValues(method, route).Observe(d.Seconds())
}

// RecordGRPC 记录一次 gRPC 请求。
func (m *Metrics) RecordGRPC(method, code string, d time.Duration) {
	m.GRPCRequests.WithLabelValues(method, code).Inc()
	m.GRPCDuration.WithLabelValues(method).Observe(d.Seconds())
}

// StreamOpened 增加一个活跃 gRPC 服务端流。
func (m *Metrics) StreamOpened() { m.GRPCActiveStreams.Inc() }

// StreamClosed 减少一个已结束的 gRPC 服务端流。
func (m *Metrics) StreamClosed() { m.GRPCActiveStreams.Dec() }

// SetWSConns 更新 WebSocket 在线连接数。
func (m *Metrics) SetWSConns(n int) { m.WSConns.Set(float64(n)) }

// Handler 返回 /metrics 端点处理器（仅暴露本应用注册的指标，不含默认注册表）。
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
