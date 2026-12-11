// Package metrics 是框架内置的 Prometheus 文本格式指标实现：
// HTTP/gRPC 请求计数与延迟直方图、WebSocket 在线连接数、基础 Go 运行时指标。
// 不依赖 prometheus/client_golang，通过 /metrics 端点输出 text exposition 0.0.4。
package metrics

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

// DefBuckets 是默认延迟直方图分桶（秒）。
var DefBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// Metrics 应用指标集合。
type Metrics struct {
	namespace   string
	started     time.Time
	customMu    sync.Mutex
	custom      []customMetric
	customNames map[string]bool

	HTTPRequests             *CounterVec
	HTTPDuration             *HistogramVec
	HTTPInflight             *Gauge
	HTTPRequestBytes         *HistogramVec
	HTTPResponseBytes        *HistogramVec
	GRPCRequests             *CounterVec
	GRPCDuration             *HistogramVec
	GRPCActiveStreams        *Gauge
	GRPCActiveUnary          *Gauge
	GRPCStreamLimit          *Gauge
	GRPCRequestBytes         *HistogramVec
	GRPCResponseBytes        *HistogramVec
	WSConns                  *Gauge
	SecurityEvents           *CounterVec
	SecurityExportTimeouts   *Counter
	MQMessages               *CounterVec
	MQDuration               *HistogramVec
	MQQueueDepth             *GaugeVec
	HTTPClientRequests       *CounterVec
	HTTPClientDuration       *HistogramVec
	ArchiveRuns              *CounterVec
	ArchiveRecords           *CounterVec
	ArchiveLastSuccess       *GaugeVec
	ArchiveObjects           *CounterVec
	HTTPClientConns          *CounterVec
	HTTPClientPhases         *HistogramVec
	HTTPClientRequestBytes   *HistogramVec
	HTTPClientResponseBytes  *HistogramVec
	MQKafkaBacklog           *GaugeVec
	MQDeadLetters            *CounterVec
	MQBacklog                *GaugeVec
	DBOpen                   *Gauge
	DBInUse                  *Gauge
	DBIdle                   *Gauge
	DBWaitCount              *Counter
	DBWaitDuration           *Counter
	DBQueries                *CounterVec
	DBQueryDuration          *HistogramVec
	DBSlowQueries            *Counter
	DBErrors                 *CounterVec
	RedisPoolOpen            *Gauge
	RedisPoolIdle            *Gauge
	RedisPoolInUse           *Gauge
	RedisWaitCount           *Counter
	RedisWaitDuration        *Counter
	RedisSlowLogDrops        *Counter
	CacheHits                *Counter
	CacheMisses              *Counter
	RedisCommands            *CounterVec
	RedisDuration            *HistogramVec
	OutboxEvents             *GaugeVec
	OutboxPublish            *CounterVec
	OutboxPublishTime        *HistogramVec
	OutboxLeaseConflicts     *Counter
	OutboxAttempts           *HistogramVec
	OutboxLeaseRenewals      *Counter
	OutboxLeaseRenewFailures *Counter
	WorkerActive             *Gauge
	WorkerQueue              *Gauge
	WorkerSucceeded          *Counter
	WorkerFailed             *Counter
	WorkerRetries            *Counter
	UploadChunks             *CounterVec
	UploadBytes              *Counter
	UploadCompleted          *Counter
	UploadSessions           *CounterVec
	UploadCleanups           *CounterVec
	UploadCleanupRemoved     *Counter
	WebhookDeliveries        *CounterVec
	WebhookDuration          *HistogramVec
	WebhookAttempts          *HistogramVec
	NotifyDeliveries         *CounterVec
	NotifyDuration           *HistogramVec
	NotifyErrors             *CounterVec
	BuildInfo                *GaugeVec
	TLSExpiry                *GaugeVec
	TLSClientCAExpiry        *GaugeVec
	SMSDeliveries            *CounterVec
	SMSDuration              *HistogramVec
	SMSErrors                *CounterVec
	MailDeliveries           *CounterVec
	MailDuration             *HistogramVec
	MailErrors               *CounterVec
	HealthChecks             *CounterVec
	HealthDuration           *HistogramVec
	HealthReady              *Gauge
	AuthEvents               *CounterVec
	RateLimitRejections      *CounterVec
	CronRuns                 *CounterVec
	CronDuration             *HistogramVec
	CronNextRun              *GaugeVec
	WebPushDeliveries        *CounterVec
	WebPushDuration          *HistogramVec
	WebPushErrors            *CounterVec
}

// SetTLSExpiry 更新 TLS 证书过期时间。
func (m *Metrics) SetTLSExpiry(server string, notAfter time.Time) {
	if m != nil && m.TLSExpiry != nil && !notAfter.IsZero() {
		m.TLSExpiry.WithLabelValues(server).Set(float64(notAfter.Unix()))
	}
}

// SetTLSClientCAExpiry 更新客户端 CA 最早过期时间。
func (m *Metrics) SetTLSClientCAExpiry(server string, notAfter time.Time) {
	if m != nil && m.TLSClientCAExpiry != nil && !notAfter.IsZero() {
		m.TLSClientCAExpiry.WithLabelValues(server).Set(float64(notAfter.Unix()))
	}
}

// SanitizeNamespace 把应用名转换为合法的 Prometheus namespace。
func SanitizeNamespace(namespace string) string {
	if namespace == "" {
		return "app"
	}
	var b strings.Builder
	for _, r := range namespace {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "app"
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "app_" + out
	}
	return out
}

type customMetric interface {
	write(*bytes.Buffer)
	metricName() string
}

func (m *Metrics) customName(name string) string {
	if name == "" {
		name = "custom"
	}
	return m.namespace + "_" + SanitizeNamespace(name)
}

// RegisterCounter 注册业务自定义 Counter，返回句柄。应在启动阶段调用。
func (m *Metrics) RegisterCounter(name, help string) *Counter {
	c := NewCounter(m.customName(name), help)
	m.addCustom(c)
	return c
}

// RegisterCounterVec 注册业务自定义 CounterVec。应在启动阶段调用。
func (m *Metrics) RegisterCounterVec(name, help string, labels ...string) *CounterVec {
	c := NewCounterVec(m.customName(name), help, labels...)
	m.addCustom(c)
	return c
}

// RegisterHistogram 注册不带标签的业务自定义 Histogram。应在启动阶段调用。
func (m *Metrics) RegisterHistogram(name, help string, buckets ...float64) *HistogramVec {
	h := NewHistogramVec(m.customName(name), help, buckets)
	m.addCustom(h)
	return h
}

// RegisterHistogramVec 注册带标签的业务自定义 Histogram。应在启动阶段调用。
func (m *Metrics) RegisterHistogramVec(name, help string, buckets []float64, labels ...string) *HistogramVec {
	h := NewHistogramVec(m.customName(name), help, buckets, labels...)
	m.addCustom(h)
	return h
}

// RegisterGauge 注册业务自定义 Gauge。应在启动阶段调用。
func (m *Metrics) RegisterGauge(name, help string) *Gauge {
	g := NewGauge(m.customName(name), help)
	m.addCustom(g)
	return g
}

func (m *Metrics) addCustom(metric customMetric) {
	m.customMu.Lock()
	defer m.customMu.Unlock()
	if m.customNames[metric.metricName()] {
		panic("metrics: duplicate custom metric " + metric.metricName())
	}
	m.customNames[metric.metricName()] = true
	m.custom = append(m.custom, metric)
}

// New 创建指标集合。namespace 一般取应用名。
func New(namespace string) *Metrics {
	namespace = SanitizeNamespace(namespace)
	m := &Metrics{namespace: namespace, started: time.Now(), customNames: map[string]bool{}}
	m.HTTPRequests = NewCounterVec(namespace+"_http_requests_total",
		"HTTP requests by method, route pattern and status.", "method", "route", "status")
	m.HTTPInflight = NewGauge(namespace+"_http_inflight_requests", "Current in-flight HTTP requests.")
	m.HTTPRequestBytes = NewHistogramVec(namespace+"_http_request_bytes",
		"HTTP request body bytes by route.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "route")
	m.HTTPResponseBytes = NewHistogramVec(namespace+"_http_response_bytes",
		"HTTP response body bytes by route.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "route")
	m.HTTPDuration = NewHistogramVec(namespace+"_http_request_duration_seconds",
		"HTTP request latency by method and route pattern.", DefBuckets, "method", "route")
	m.GRPCRequests = NewCounterVec(namespace+"_grpc_requests_total",
		"gRPC requests by method and status code.", "method", "code")
	m.GRPCDuration = NewHistogramVec(namespace+"_grpc_request_duration_seconds",
		"gRPC request latency by method.", DefBuckets, "method")
	m.GRPCActiveStreams = NewGauge(namespace+"_grpc_streams_active", "Current active gRPC server streams.")
	m.GRPCActiveUnary = NewGauge(namespace+"_grpc_unary_active", "Current active gRPC unary requests.")
	m.GRPCStreamLimit = NewGauge(namespace+"_grpc_concurrent_streams_limit", "Configured gRPC max concurrent streams (0=default).")
	m.GRPCRequestBytes = NewHistogramVec(namespace+"_grpc_request_bytes",
		"gRPC unary request message bytes by method.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "method")
	m.GRPCResponseBytes = NewHistogramVec(namespace+"_grpc_response_bytes",
		"gRPC unary response message bytes by method.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "method")
	m.WSConns = NewGauge(namespace+"_ws_connections", "Current WebSocket connections.")
	m.SecurityEvents = NewCounterVec(namespace+"_security_events_total",
		"Security rejections by protocol and reason.", "protocol", "reason")
	m.SecurityExportTimeouts = NewCounter(namespace+"_security_export_observer_timeouts_total",
		"Security event export observer timeouts.")
	m.MQMessages = NewCounterVec(namespace+"_mq_messages_total",
		"MQ messages handled by topic and result.", "topic", "result")
	m.MQDuration = NewHistogramVec(namespace+"_mq_handler_duration_seconds",
		"MQ handler latency by topic.", DefBuckets, "topic")
	m.MQQueueDepth = NewGaugeVec(namespace+"_mq_subscriber_queue_depth",
		"Current in-process MQ subscriber queue depth by topic.", "topic")
	m.HTTPClientRequests = NewCounterVec(namespace+"_http_client_requests_total",
		"Downstream HTTP client requests by client, method and status.", "client", "method", "status")
	m.HTTPClientDuration = NewHistogramVec(namespace+"_http_client_duration_seconds",
		"Downstream HTTP client latency by client and method.", DefBuckets, "client", "method")
	m.ArchiveRuns = NewCounterVec(namespace+"_archive_runs_total",
		"Archive maintenance runs by kind and result.", "kind", "result")
	m.ArchiveRecords = NewCounterVec(namespace+"_archived_records_total",
		"Archived records by kind.", "kind")
	m.ArchiveLastSuccess = NewGaugeVec(namespace+"_archive_last_success_timestamp_seconds",
		"Last successful archive run timestamp by kind.", "kind")
	m.ArchiveObjects = NewCounterVec(namespace+"_archived_objects_total",
		"Archived data and checksum objects by kind.", "kind")
	m.HTTPClientConns = NewCounterVec(namespace+"_http_client_connections_total",
		"Downstream HTTP connections by client and reuse state.", "client", "state")
	m.HTTPClientPhases = NewHistogramVec(namespace+"_http_client_phase_duration_seconds",
		"Downstream HTTP connection phase latency (dns/connect/tls).", DefBuckets, "client", "phase")
	m.HTTPClientRequestBytes = NewHistogramVec(namespace+"_http_client_request_bytes",
		"Downstream HTTP request body bytes by client.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "client")
	m.HTTPClientResponseBytes = NewHistogramVec(namespace+"_http_client_response_bytes",
		"Downstream HTTP response body bytes by client.", []float64{256, 1024, 4096, 16384, 65536, 262144, 1048576}, "client")
	m.MQKafkaBacklog = NewGaugeVec(namespace+"_mq_kafka_backlog",
		"Kafka consumer group lag or topic message count by topic/group.", "topic", "group")
	m.MQDeadLetters = NewCounterVec(namespace+"_mq_dead_letters_total",
		"Messages moved to dead letter by original topic.", "topic")
	m.MQBacklog = NewGaugeVec(namespace+"_mq_backlog", "MQ backlog from health checks by topic/group.", "topic", "group")
	m.DBOpen = NewGauge(namespace+"_db_open_connections", "Current open database connections.")
	m.DBInUse = NewGauge(namespace+"_db_in_use_connections", "Current in-use database connections.")
	m.DBIdle = NewGauge(namespace+"_db_idle_connections", "Current idle database connections.")
	m.DBWaitCount = NewCounter(namespace+"_db_wait_count_total", "Total database connection waits.")
	m.DBWaitDuration = NewCounter(namespace+"_db_wait_duration_seconds_total", "Total time waiting for database connections.")
	m.DBQueries = NewCounterVec(namespace+"_db_queries_total", "Database queries by result.", "result")
	m.DBQueryDuration = NewHistogramVec(namespace+"_db_query_duration_seconds", "Database query latency.", DefBuckets)
	m.DBSlowQueries = NewCounter(namespace+"_db_slow_queries_total", "Database queries above the slow threshold.")
	m.DBErrors = NewCounterVec(namespace+"_db_errors_total", "Database errors by kind.", "kind")
	m.RedisPoolOpen = NewGauge(namespace+"_redis_pool_open_connections", "Current Redis open connections.")
	m.RedisPoolIdle = NewGauge(namespace+"_redis_pool_idle_connections", "Current Redis idle connections.")
	m.RedisPoolInUse = NewGauge(namespace+"_redis_pool_in_use_connections", "Current Redis in-use connections.")
	m.RedisWaitCount = NewCounter(namespace+"_redis_pool_wait_count_total", "Total Redis pool waits.")
	m.RedisWaitDuration = NewCounter(namespace+"_redis_pool_wait_duration_seconds_total", "Total time waiting for Redis connections.")
	m.RedisSlowLogDrops = NewCounter(namespace+"_redis_slow_logs_dropped_total", "Redis slow command logs dropped by rate limiting.")
	m.CacheHits = NewCounter(namespace+"_cache_hits_total", "Cache hits.")
	m.CacheMisses = NewCounter(namespace+"_cache_misses_total", "Cache misses.")
	m.RedisCommands = NewCounterVec(namespace+"_redis_commands_total",
		"Redis commands by command and result.", "command", "result")
	m.RedisDuration = NewHistogramVec(namespace+"_redis_command_duration_seconds",
		"Redis command latency by command.", DefBuckets, "command")
	m.OutboxEvents = NewGaugeVec(namespace+"_outbox_events", "Current outbox events by state.", "state")
	m.OutboxPublish = NewCounterVec(namespace+"_outbox_publish_total", "Outbox publish attempts by result.", "result")
	m.OutboxPublishTime = NewHistogramVec(namespace+"_outbox_publish_duration_seconds", "Outbox publish latency.", DefBuckets)
	m.OutboxLeaseConflicts = NewCounter(namespace+"_outbox_lease_conflicts_total", "Outbox claim conflicts due to concurrent relays.")
	m.OutboxAttempts = NewHistogramVec(namespace+"_outbox_attempts", "Outbox delivery attempts per finished event.", []float64{1, 2, 3, 5, 10, 20, 50, 100})
	m.OutboxLeaseRenewals = NewCounter(namespace+"_outbox_lease_renewals_total", "Successful outbox lease renewals during publish.")
	m.OutboxLeaseRenewFailures = NewCounter(namespace+"_outbox_lease_renew_failures_total", "Failed outbox lease renewals during publish.")
	m.WorkerActive = NewGauge(namespace+"_worker_active_tasks", "Current active worker tasks.")
	m.WorkerQueue = NewGauge(namespace+"_worker_queue_depth", "Current worker queue depth.")
	m.WorkerSucceeded = NewCounter(namespace+"_worker_succeeded_total", "Worker tasks succeeded.")
	m.WorkerFailed = NewCounter(namespace+"_worker_failed_total", "Worker tasks failed after retries.")
	m.WorkerRetries = NewCounter(namespace+"_worker_retries_total", "Worker task retries.")
	m.UploadChunks = NewCounterVec(namespace+"_upload_chunks_total", "Upload chunks by result.", "result")
	m.UploadBytes = NewCounter(namespace+"_upload_bytes_total", "Uploaded chunk bytes.")
	m.UploadCompleted = NewCounter(namespace+"_upload_completed_total", "Completed uploads.")
	m.UploadSessions = NewCounterVec(namespace+"_upload_sessions_total", "Upload sessions by lifecycle result.", "result")
	m.UploadCleanups = NewCounterVec(namespace+"_upload_cleanup_runs_total", "Upload cleanup runs by result.", "result")
	m.UploadCleanupRemoved = NewCounter(namespace+"_upload_cleanup_removed_total", "Expired upload sessions removed.")
	m.WebhookDeliveries = NewCounterVec(namespace+"_webhook_deliveries_total", "Webhook deliveries by result.", "result")
	m.WebhookDuration = NewHistogramVec(namespace+"_webhook_delivery_duration_seconds", "Webhook delivery latency.", DefBuckets)
	m.WebhookAttempts = NewHistogramVec(namespace+"_webhook_attempts", "Webhook delivery attempts.", []float64{1, 2, 3, 5})
	m.NotifyDeliveries = NewCounterVec(namespace+"_notify_deliveries_total", "Notify channel deliveries by provider and result.", "provider", "result")
	m.NotifyDuration = NewHistogramVec(namespace+"_notify_duration_seconds", "Notify channel delivery latency by provider.", DefBuckets, "provider")
	m.NotifyErrors = NewCounterVec(namespace+"_notify_errors_total", "Notify channel errors by provider and reason.", "provider", "reason")
	m.BuildInfo = NewGaugeVec(namespace+"_build_info", "Build information.", "version", "commit", "go_version")
	m.TLSExpiry = NewGaugeVec(namespace+"_tls_certificate_expiry_timestamp_seconds", "TLS certificate NotAfter by server.", "server")
	m.TLSClientCAExpiry = NewGaugeVec(namespace+"_tls_client_ca_expiry_timestamp_seconds", "Earliest client CA certificate NotAfter by server.", "server")
	m.SMSDeliveries = NewCounterVec(namespace+"_sms_deliveries_total", "SMS deliveries by provider and result.", "provider", "result")
	m.SMSDuration = NewHistogramVec(namespace+"_sms_duration_seconds", "SMS delivery latency by provider.", DefBuckets, "provider")
	m.SMSErrors = NewCounterVec(namespace+"_sms_errors_total", "SMS errors by provider and reason.", "provider", "reason")
	m.MailDeliveries = NewCounterVec(namespace+"_mail_deliveries_total", "Mail deliveries by provider and result.", "provider", "result")
	m.MailDuration = NewHistogramVec(namespace+"_mail_duration_seconds", "Mail delivery latency by provider.", DefBuckets, "provider")
	m.MailErrors = NewCounterVec(namespace+"_mail_errors_total", "Mail errors by provider and reason.", "provider", "reason")
	m.HealthChecks = NewCounterVec(namespace+"_health_checks_total", "Readiness dependency checks by name and result.", "name", "result")
	m.HealthDuration = NewHistogramVec(namespace+"_health_check_duration_seconds", "Readiness dependency check latency by name.", DefBuckets, "name")
	m.HealthReady = NewGauge(namespace+"_health_ready", "1 when the instance is ready, 0 when draining/not ready.")
	m.AuthEvents = NewCounterVec(namespace+"_auth_events_total", "Authentication guard events.", "event")
	m.RateLimitRejections = NewCounterVec(namespace+"_rate_limit_rejections_total", "Rate limit rejections by scope and reason.", "scope", "reason")
	m.CronRuns = NewCounterVec(namespace+"_cron_runs_total", "Cron job runs by job and result.", "job", "result")
	m.CronDuration = NewHistogramVec(namespace+"_cron_duration_seconds", "Cron job duration by job.", DefBuckets, "job")
	m.CronNextRun = NewGaugeVec(namespace+"_cron_next_run_timestamp_seconds", "Next scheduled run by job.", "job")
	m.WebPushDeliveries = NewCounterVec(namespace+"_webpush_deliveries_total", "Web Push deliveries by result.", "result")
	m.WebPushDuration = NewHistogramVec(namespace+"_webpush_duration_seconds", "Web Push delivery latency.", DefBuckets)
	m.WebPushErrors = NewCounterVec(namespace+"_webpush_errors_total", "Web Push errors by reason.", "reason")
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

// RecordHTTPBytes 记录 HTTP 请求/响应体大小；负数忽略。
func (m *Metrics) RecordHTTPBytes(route string, request, response int64) {
	if m == nil {
		return
	}
	if route == "" {
		route = "unmatched"
	}
	if m.HTTPRequestBytes != nil && request >= 0 {
		m.HTTPRequestBytes.WithLabelValues(route).Observe(float64(request))
	}
	if m.HTTPResponseBytes != nil && response >= 0 {
		m.HTTPResponseBytes.WithLabelValues(route).Observe(float64(response))
	}
}

// HTTPInflightInc 增加活跃 HTTP 请求数。
func (m *Metrics) HTTPInflightInc() {
	if m != nil && m.HTTPInflight != nil {
		m.HTTPInflight.Inc()
	}
}

// HTTPInflightDec 减少活跃 HTTP 请求数。
func (m *Metrics) HTTPInflightDec() {
	if m != nil && m.HTTPInflight != nil {
		m.HTTPInflight.Dec()
	}
}

// RecordGRPCBytes 记录 gRPC unary 请求/响应消息大小；负数忽略。
func (m *Metrics) RecordGRPCBytes(method string, request, response int) {
	if m == nil {
		return
	}
	if m.GRPCRequestBytes != nil && request >= 0 {
		m.GRPCRequestBytes.WithLabelValues(method).Observe(float64(request))
	}
	if m.GRPCResponseBytes != nil && response >= 0 {
		m.GRPCResponseBytes.WithLabelValues(method).Observe(float64(response))
	}
}

// RecordGRPC 记录一次 gRPC 请求。
func (m *Metrics) RecordGRPC(method, code string, d time.Duration) {
	m.GRPCRequests.WithLabelValues(method, code).Inc()
	m.GRPCDuration.WithLabelValues(method).Observe(d.Seconds())
}

// UnaryStarted 增加一个活跃 gRPC unary 请求。
func (m *Metrics) UnaryStarted() {
	if m != nil && m.GRPCActiveUnary != nil {
		m.GRPCActiveUnary.Inc()
	}
}

// UnaryFinished 减少一个活跃 gRPC unary 请求。
func (m *Metrics) UnaryFinished() {
	if m != nil && m.GRPCActiveUnary != nil {
		m.GRPCActiveUnary.Dec()
	}
}

// SetGRPCStreamLimit 设置配置的 gRPC 并发流上限。
func (m *Metrics) SetGRPCStreamLimit(limit int64) {
	if m != nil && m.GRPCStreamLimit != nil {
		m.GRPCStreamLimit.Set(float64(limit))
	}
}

// StreamOpened 增加一个活跃 gRPC 服务端流。
func (m *Metrics) StreamOpened() { m.GRPCActiveStreams.Inc() }

// StreamClosed 减少一个已结束的 gRPC 服务端流。
func (m *Metrics) StreamClosed() { m.GRPCActiveStreams.Dec() }

// SetWSConns 更新 WebSocket 在线连接数。
func (m *Metrics) SetWSConns(n int) { m.WSConns.Set(float64(n)) }

// RecordMQBacklog 记录一次积压检查结果。
func (m *Metrics) RecordMQBacklog(topic, group string, value int64) {
	if m != nil && m.MQBacklog != nil {
		m.MQBacklog.WithLabelValues(topic, group).Set(float64(value))
	}
}

// RecordMQDeadLetter 记录一次死信投递。
func (m *Metrics) RecordMQDeadLetter(topic string) {
	if m != nil && m.MQDeadLetters != nil && topic != "" {
		m.MQDeadLetters.WithLabelValues(topic).Inc()
	}
}

// RecordMQKafkaBacklog 记录 Kafka 积压查询结果。
func (m *Metrics) RecordMQKafkaBacklog(topic, group string, value int64) {
	if m == nil || m.MQKafkaBacklog == nil {
		return
	}
	m.MQKafkaBacklog.WithLabelValues(topic, group).Set(float64(value))
}

// RecordDBQuery 记录一次数据库查询耗时与结果。
func (m *Metrics) RecordDBQuery(d time.Duration, slow bool, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if errors.Is(err, gorm.ErrRecordNotFound) {
		result = "not_found"
	} else if err != nil {
		result = "error"
	}
	if m.DBQueries != nil {
		m.DBQueries.WithLabelValues(result).Inc()
	}
	if m.DBQueryDuration != nil {
		m.DBQueryDuration.WithLabelValues().Observe(d.Seconds())
	}
	if slow && m.DBSlowQueries != nil {
		m.DBSlowQueries.Inc()
	}
}

// RecordDBError 记录数据库错误类型。
func (m *Metrics) RecordDBError(kind string) {
	if m != nil && m.DBErrors != nil && kind != "" {
		m.DBErrors.WithLabelValues(kind).Inc()
	}
}

// RecordDBStats 更新数据库连接池指标。
func (m *Metrics) RecordDBStats(stats sql.DBStats) {
	if m == nil {
		return
	}
	if m.DBOpen != nil {
		m.DBOpen.Set(float64(stats.OpenConnections))
	}
	if m.DBInUse != nil {
		m.DBInUse.Set(float64(stats.InUse))
	}
	if m.DBIdle != nil {
		m.DBIdle.Set(float64(stats.Idle))
	}
	if m.DBWaitCount != nil && stats.WaitCount > 0 {
		m.DBWaitCount.Add(uint64(stats.WaitCount))
	}
	if m.DBWaitDuration != nil && stats.WaitDuration > 0 {
		m.DBWaitDuration.Add(uint64(stats.WaitDuration / time.Second))
	}
}

// RecordCacheHit 记录一次缓存命中。
func (m *Metrics) RecordCacheHit() {
	if m != nil && m.CacheHits != nil {
		m.CacheHits.Inc()
	}
}

// RecordCacheMiss 记录一次缓存未命中。
func (m *Metrics) RecordCacheMiss() {
	if m != nil && m.CacheMisses != nil {
		m.CacheMisses.Inc()
	}
}

// RecordRedisSlowLogDrop 记录一次被限流丢弃的慢命令日志。
func (m *Metrics) RecordRedisSlowLogDrop() {
	if m != nil && m.RedisSlowLogDrops != nil {
		m.RedisSlowLogDrops.Inc()
	}
}

// RecordRedisCommand 记录一次 Redis 命令结果与耗时。
func (m *Metrics) RecordRedisCommand(command string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.RedisCommands != nil {
		m.RedisCommands.WithLabelValues(command, result).Inc()
	}
	if m.RedisDuration != nil {
		m.RedisDuration.WithLabelValues(command).Observe(d.Seconds())
	}
}

// RecordOutboxPublish 记录一次 outbox 发布结果与耗时。
func (m *Metrics) RecordOutboxPublish(d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.OutboxPublish != nil {
		m.OutboxPublish.WithLabelValues(result).Inc()
	}
	if m.OutboxPublishTime != nil {
		m.OutboxPublishTime.WithLabelValues().Observe(d.Seconds())
	}
}

// RecordOutboxLeaseRenewal 记录一次租约续期结果。
func (m *Metrics) RecordOutboxLeaseRenewal(ok bool) {
	if m == nil {
		return
	}
	if ok && m.OutboxLeaseRenewals != nil {
		m.OutboxLeaseRenewals.Inc()
	}
	if !ok && m.OutboxLeaseRenewFailures != nil {
		m.OutboxLeaseRenewFailures.Inc()
	}
}

// RecordOutboxAttempts 记录事件完成/失败时的尝试次数。
func (m *Metrics) RecordOutboxAttempts(attempts int) {
	if m != nil && m.OutboxAttempts != nil && attempts > 0 {
		m.OutboxAttempts.WithLabelValues().Observe(float64(attempts))
	}
}

// RecordOutboxLeaseConflict 记录一次被其他实例抢先领取的事件。
func (m *Metrics) RecordOutboxLeaseConflict() {
	if m != nil && m.OutboxLeaseConflicts != nil {
		m.OutboxLeaseConflicts.Inc()
	}
}

// SetBuildInfo 设置 build_info 指标（值为 1）。
func (m *Metrics) SetBuildInfo(version, commit string) {
	if m == nil || m.BuildInfo == nil {
		return
	}
	m.BuildInfo.WithLabelValues(version, commit, runtime.Version()).Set(1)
}

// RecordWebPushError 记录一次 Web Push 失败原因。
func (m *Metrics) RecordWebPushError(reason string) {
	if m != nil && m.WebPushErrors != nil && reason != "" {
		m.WebPushErrors.WithLabelValues(reason).Inc()
	}
}

// RecordWebPush 记录一次 Web Push 投递结果与耗时。
func (m *Metrics) RecordWebPush(d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.WebPushDeliveries != nil {
		m.WebPushDeliveries.WithLabelValues(result).Inc()
	}
	if m.WebPushDuration != nil {
		m.WebPushDuration.WithLabelValues().Observe(d.Seconds())
	}
}

// SetCronNextRun 更新任务下一次运行时间。
func (m *Metrics) SetCronNextRun(job string, at time.Time) {
	if m != nil && m.CronNextRun != nil {
		value := 0.0
		if !at.IsZero() {
			value = float64(at.Unix())
		}
		m.CronNextRun.WithLabelValues(job).Set(value)
	}
}

// RecordCronResult 记录一次 cron 任务结果与耗时。
func (m *Metrics) RecordCronResult(job string, d time.Duration, result string) {
	if m == nil {
		return
	}
	if m.CronRuns != nil {
		m.CronRuns.WithLabelValues(job, result).Inc()
	}
	if m.CronDuration != nil {
		m.CronDuration.WithLabelValues(job).Observe(d.Seconds())
	}
}

// RecordCron 记录一次 cron 任务执行结果与耗时。
func (m *Metrics) RecordCron(job string, d time.Duration, err error) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.RecordCronResult(job, d, result)
}

// RecordSecurityExportTimeout 记录一次导出观察者超时。
func (m *Metrics) RecordSecurityExportTimeout() {
	if m != nil && m.SecurityExportTimeouts != nil {
		m.SecurityExportTimeouts.Inc()
	}
}

// RecordRateLimitRejection 记录一次限流拒绝。
func (m *Metrics) RecordRateLimitRejection(scope, reason string) {
	if m != nil && m.RateLimitRejections != nil {
		m.RateLimitRejections.WithLabelValues(scope, reason).Inc()
	}
}

// RecordAuthEvent 记录认证守卫事件。
func (m *Metrics) RecordAuthEvent(event string) {
	if m != nil && m.AuthEvents != nil && event != "" {
		m.AuthEvents.WithLabelValues(event).Inc()
	}
}

// RecordHealthCheck 记录一次依赖探活结果与耗时。
func (m *Metrics) RecordHealthCheck(name string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.HealthChecks != nil {
		m.HealthChecks.WithLabelValues(name, result).Inc()
	}
	if m.HealthDuration != nil {
		m.HealthDuration.WithLabelValues(name).Observe(d.Seconds())
	}
}

// SetHealthReady 更新 readiness 状态指标。
func (m *Metrics) SetHealthReady(ready bool) {
	if m != nil && m.HealthReady != nil {
		value := 0.0
		if ready {
			value = 1
		}
		m.HealthReady.Set(value)
	}
}

// RecordMailError 记录邮件失败原因。
func (m *Metrics) RecordMailError(provider, reason string) {
	if m != nil && m.MailErrors != nil && reason != "" {
		m.MailErrors.WithLabelValues(provider, reason).Inc()
	}
}

// RecordMail 记录一次邮件投递结果与耗时。
func (m *Metrics) RecordMail(provider string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.MailDeliveries != nil {
		m.MailDeliveries.WithLabelValues(provider, result).Inc()
	}
	if m.MailDuration != nil {
		m.MailDuration.WithLabelValues(provider).Observe(d.Seconds())
	}
}

// RecordSMSError 记录短信失败原因。
func (m *Metrics) RecordSMSError(provider, reason string) {
	if m != nil && m.SMSErrors != nil && reason != "" {
		m.SMSErrors.WithLabelValues(provider, reason).Inc()
	}
}

// RecordSMS 记录一次短信投递结果与耗时。
func (m *Metrics) RecordSMS(provider string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.SMSDeliveries != nil {
		m.SMSDeliveries.WithLabelValues(provider, result).Inc()
	}
	if m.SMSDuration != nil {
		m.SMSDuration.WithLabelValues(provider).Observe(d.Seconds())
	}
}

// RecordNotifyError 记录通知渠道失败原因。
func (m *Metrics) RecordNotifyError(provider, reason string) {
	if m != nil && m.NotifyErrors != nil && reason != "" {
		m.NotifyErrors.WithLabelValues(provider, reason).Inc()
	}
}

// RecordNotify 记录一次通知渠道投递结果与耗时。
func (m *Metrics) RecordNotify(provider string, d time.Duration, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.NotifyDeliveries != nil {
		m.NotifyDeliveries.WithLabelValues(provider, result).Inc()
	}
	if m.NotifyDuration != nil {
		m.NotifyDuration.WithLabelValues(provider).Observe(d.Seconds())
	}
}

// RecordWebhook 记录一次 Webhook 投递结果、耗时与尝试次数。
func (m *Metrics) RecordWebhook(d time.Duration, attempts int, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.WebhookDeliveries != nil {
		m.WebhookDeliveries.WithLabelValues(result).Inc()
	}
	if m.WebhookDuration != nil {
		m.WebhookDuration.WithLabelValues().Observe(d.Seconds())
	}
	if m.WebhookAttempts != nil && attempts > 0 {
		m.WebhookAttempts.WithLabelValues().Observe(float64(attempts))
	}
}

// RecordUploadCleanup 记录一次上传清理任务结果。
func (m *Metrics) RecordUploadCleanup(err error, removed int) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.UploadCleanups != nil {
		m.UploadCleanups.WithLabelValues(result).Inc()
	}
	if err == nil && m.UploadCleanupRemoved != nil && removed > 0 {
		m.UploadCleanupRemoved.Add(uint64(removed))
	}
}

// RecordUploadSession 记录上传会话生命周期事件。
func (m *Metrics) RecordUploadSession(result string) {
	if m != nil && m.UploadSessions != nil && result != "" {
		m.UploadSessions.WithLabelValues(result).Inc()
	}
}

// RecordUploadChunk 记录一次分片上传结果。
func (m *Metrics) RecordUploadChunk(err error) {
	if m == nil || m.UploadChunks == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.UploadChunks.WithLabelValues(result).Inc()
}

// RecordUploadBytes 记录成功写入的分片字节数。
func (m *Metrics) RecordUploadBytes(n int64) {
	if m != nil && m.UploadBytes != nil && n > 0 {
		m.UploadBytes.Add(uint64(n))
	}
}

// RecordUploadCompleted 记录一次完成的上传。
func (m *Metrics) RecordUploadCompleted() {
	if m != nil && m.UploadCompleted != nil {
		m.UploadCompleted.Inc()
	}
}

// RecordWorker 更新 worker 池指标；累计值为增量。
func (m *Metrics) RecordWorker(active, queue int, succeeded, failed, retries uint64) {
	if m == nil {
		return
	}
	if m.WorkerActive != nil {
		m.WorkerActive.Set(float64(active))
	}
	if m.WorkerQueue != nil {
		m.WorkerQueue.Set(float64(queue))
	}
	if m.WorkerSucceeded != nil && succeeded > 0 {
		m.WorkerSucceeded.Add(succeeded)
	}
	if m.WorkerFailed != nil && failed > 0 {
		m.WorkerFailed.Add(failed)
	}
	if m.WorkerRetries != nil && retries > 0 {
		m.WorkerRetries.Add(retries)
	}
}

// RecordOutbox 更新 outbox 各状态数量。
func (m *Metrics) RecordOutbox(pending, published, failed, leased int64) {
	if m == nil || m.OutboxEvents == nil {
		return
	}
	m.OutboxEvents.WithLabelValues("pending").Set(float64(pending))
	m.OutboxEvents.WithLabelValues("published").Set(float64(published))
	m.OutboxEvents.WithLabelValues("failed").Set(float64(failed))
	m.OutboxEvents.WithLabelValues("leased").Set(float64(leased))
}

// RecordRedisPool 更新 Redis 连接池指标；wait 参数为增量。
func (m *Metrics) RecordRedisPool(open, idle, inUse int, waitCount int64, waitDuration time.Duration) {
	if m == nil {
		return
	}
	if m.RedisPoolOpen != nil {
		m.RedisPoolOpen.Set(float64(open))
	}
	if m.RedisPoolIdle != nil {
		m.RedisPoolIdle.Set(float64(idle))
	}
	if m.RedisPoolInUse != nil {
		m.RedisPoolInUse.Set(float64(inUse))
	}
	if m.RedisWaitCount != nil && waitCount > 0 {
		m.RedisWaitCount.Add(uint64(waitCount))
	}
	if m.RedisWaitDuration != nil && waitDuration > 0 {
		m.RedisWaitDuration.Add(uint64(waitDuration / time.Second))
	}
}

// RecordHTTPClientRequestBytes 记录下游请求体大小。
func (m *Metrics) RecordHTTPClientRequestBytes(client string, n int) {
	if m == nil || m.HTTPClientRequestBytes == nil {
		return
	}
	m.HTTPClientRequestBytes.WithLabelValues(client).Observe(float64(n))
}

// RecordHTTPClientResponseBytes 记录下游响应体大小。
func (m *Metrics) RecordHTTPClientResponseBytes(client string, n int) {
	if m == nil || m.HTTPClientResponseBytes == nil {
		return
	}
	m.HTTPClientResponseBytes.WithLabelValues(client).Observe(float64(n))
}

// RecordHTTPClientPhase 记录下游 DNS/连接/TLS 握手耗时。
func (m *Metrics) RecordHTTPClientPhase(client, phase string, d time.Duration) {
	if m == nil || m.HTTPClientPhases == nil {
		return
	}
	m.HTTPClientPhases.WithLabelValues(client, phase).Observe(d.Seconds())
}

// RecordArchiveObjects 记录归档写入的数据/校验和对象数。
func (m *Metrics) RecordArchiveObjects(kind string, objects int64) {
	if m == nil || m.ArchiveObjects == nil || objects <= 0 {
		return
	}
	m.ArchiveObjects.WithLabelValues(kind).Add(uint64(objects))
}

// RecordHTTPClientConnection 记录下游连接新建或复用。
func (m *Metrics) RecordHTTPClientConnection(client, state string) {
	if m == nil || m.HTTPClientConns == nil {
		return
	}
	m.HTTPClientConns.WithLabelValues(client, state).Inc()
}

// RecordArchive 记录一次归档任务结果。
func (m *Metrics) RecordArchive(kind string, count int64, err error) {
	if m == nil {
		return
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	if m.ArchiveRuns != nil {
		m.ArchiveRuns.WithLabelValues(kind, result).Inc()
	}
	if err == nil {
		if m.ArchiveRecords != nil && count > 0 {
			m.ArchiveRecords.WithLabelValues(kind).Add(uint64(count))
		}
		if m.ArchiveLastSuccess != nil {
			m.ArchiveLastSuccess.WithLabelValues(kind).Set(float64(time.Now().Unix()))
		}
	}
}

// RecordHTTPClient 记录下游 HTTP 调用结果与耗时。
func (m *Metrics) RecordHTTPClient(client, method, status string, d time.Duration) {
	if m == nil {
		return
	}
	if m.HTTPClientRequests != nil {
		m.HTTPClientRequests.WithLabelValues(client, method, status).Inc()
	}
	if m.HTTPClientDuration != nil {
		m.HTTPClientDuration.WithLabelValues(client, method).Observe(d.Seconds())
	}
}

// RecordMQQueueDepth 更新进程内订阅队列深度。
func (m *Metrics) RecordMQQueueDepth(topic string, depth int) {
	if m == nil || m.MQQueueDepth == nil {
		return
	}
	m.MQQueueDepth.WithLabelValues(topic).Set(float64(depth))
}

// RecordMQMessage 记录一次 MQ 消费结果与耗时。
func (m *Metrics) RecordMQMessage(topic, result string, d time.Duration) {
	if m == nil {
		return
	}
	if m.MQMessages != nil {
		m.MQMessages.WithLabelValues(topic, result).Inc()
	}
	if m.MQDuration != nil {
		m.MQDuration.WithLabelValues(topic).Observe(d.Seconds())
	}
}

// RecordSecurityEvent 记录 HTTP/gRPC 安全拒绝事件。
func (m *Metrics) RecordSecurityEvent(protocol, reason string) {
	if m == nil || m.SecurityEvents == nil {
		return
	}
	m.SecurityEvents.WithLabelValues(protocol, reason).Inc()
}

// Handler 返回 /metrics 端点处理器。
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		var buf bytes.Buffer
		m.writeExposition(&buf)
		_, _ = w.Write(buf.Bytes())
	})
}

func (m *Metrics) writeExposition(buf *bytes.Buffer) {
	m.HTTPRequests.write(buf)
	m.HTTPDuration.write(buf)
	m.HTTPInflight.write(buf)
	m.HTTPRequestBytes.write(buf)
	m.HTTPResponseBytes.write(buf)
	m.GRPCRequests.write(buf)
	m.GRPCDuration.write(buf)
	m.GRPCActiveStreams.write(buf)
	m.GRPCActiveUnary.write(buf)
	m.GRPCStreamLimit.write(buf)
	m.GRPCRequestBytes.write(buf)
	m.GRPCResponseBytes.write(buf)
	m.WSConns.write(buf)
	m.SecurityEvents.write(buf)
	m.SecurityExportTimeouts.write(buf)
	m.MQMessages.write(buf)
	m.MQDuration.write(buf)
	m.MQQueueDepth.write(buf)
	m.HTTPClientRequests.write(buf)
	m.HTTPClientDuration.write(buf)
	m.ArchiveRuns.write(buf)
	m.ArchiveRecords.write(buf)
	m.ArchiveLastSuccess.write(buf)
	m.ArchiveObjects.write(buf)
	m.HTTPClientConns.write(buf)
	m.HTTPClientPhases.write(buf)
	m.HTTPClientRequestBytes.write(buf)
	m.HTTPClientResponseBytes.write(buf)
	m.MQKafkaBacklog.write(buf)
	m.MQDeadLetters.write(buf)
	m.MQBacklog.write(buf)
	m.customMu.Lock()
	custom := append([]customMetric(nil), m.custom...)
	m.customMu.Unlock()
	for _, metric := range custom {
		metric.write(buf)
	}
	m.DBOpen.write(buf)
	m.DBInUse.write(buf)
	m.DBIdle.write(buf)
	m.DBWaitCount.write(buf)
	m.DBWaitDuration.write(buf)
	m.DBQueries.write(buf)
	m.DBQueryDuration.write(buf)
	m.DBSlowQueries.write(buf)
	m.DBErrors.write(buf)
	m.RedisPoolOpen.write(buf)
	m.RedisPoolIdle.write(buf)
	m.RedisPoolInUse.write(buf)
	m.RedisWaitCount.write(buf)
	m.RedisWaitDuration.write(buf)
	m.RedisSlowLogDrops.write(buf)
	m.CacheHits.write(buf)
	m.CacheMisses.write(buf)
	m.RedisCommands.write(buf)
	m.RedisDuration.write(buf)
	m.OutboxEvents.write(buf)
	m.OutboxPublish.write(buf)
	m.OutboxPublishTime.write(buf)
	m.OutboxLeaseConflicts.write(buf)
	m.OutboxAttempts.write(buf)
	m.OutboxLeaseRenewals.write(buf)
	m.OutboxLeaseRenewFailures.write(buf)
	m.WorkerActive.write(buf)
	m.WorkerQueue.write(buf)
	m.WorkerSucceeded.write(buf)
	m.WorkerFailed.write(buf)
	m.WorkerRetries.write(buf)
	m.UploadChunks.write(buf)
	m.UploadBytes.write(buf)
	m.UploadCompleted.write(buf)
	m.UploadSessions.write(buf)
	m.UploadCleanups.write(buf)
	m.UploadCleanupRemoved.write(buf)
	m.WebhookDeliveries.write(buf)
	m.WebhookDuration.write(buf)
	m.WebhookAttempts.write(buf)
	m.NotifyDeliveries.write(buf)
	m.NotifyDuration.write(buf)
	m.NotifyErrors.write(buf)
	m.BuildInfo.write(buf)
	m.TLSExpiry.write(buf)
	m.TLSClientCAExpiry.write(buf)
	m.SMSDeliveries.write(buf)
	m.SMSDuration.write(buf)
	m.SMSErrors.write(buf)
	m.MailDeliveries.write(buf)
	m.MailDuration.write(buf)
	m.MailErrors.write(buf)
	m.HealthChecks.write(buf)
	m.HealthDuration.write(buf)
	m.HealthReady.write(buf)
	m.AuthEvents.write(buf)
	m.RateLimitRejections.write(buf)
	m.CronRuns.write(buf)
	m.CronDuration.write(buf)
	m.CronNextRun.write(buf)
	m.WebPushDeliveries.write(buf)
	m.WebPushDuration.write(buf)
	m.WebPushErrors.write(buf)
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	writeSimpleMetric(buf, "go_goroutines", "gauge", "Number of goroutines.", float64(runtime.NumGoroutine()))
	writeSimpleMetric(buf, "go_memstats_alloc_bytes", "gauge", "Bytes allocated and still in use.", float64(mem.Alloc))
	writeSimpleMetric(buf, "go_memstats_sys_bytes", "gauge", "Bytes obtained from system.", float64(mem.Sys))
	writeSimpleMetric(buf, "process_start_time_seconds", "gauge", "Start time of the process since unix epoch in seconds.", float64(m.started.Unix()))
}

func writeSimpleMetric(buf *bytes.Buffer, name, metricType, help string, value float64) {
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s %s\n%s %s\n", name, help, name, metricType, name, formatFloat(value))
}

// ---- Counter ----

type counter struct {
	name  string
	help  string
	value atomic.Uint64
}

func (c *counter) Inc() { c.value.Add(1) }

// Add 增加指定数量。
func (c *counter) Add(value uint64) { c.value.Add(value) }

func (c *counter) metricName() string { return c.name }

func (c *counter) write(buf *bytes.Buffer) {
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", c.name, c.help, c.name, c.name, c.value.Load())
}

// NewCounter 创建单值 counter。
var metricNameRE = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

func validateMetricName(name string) {
	if !metricNameRE.MatchString(name) {
		panic("metrics: invalid metric name " + name)
	}
}

func validateLabelNames(labels []string) {
	for _, label := range labels {
		if !metricNameRE.MatchString(label) {
			panic("metrics: invalid label name " + label)
		}
	}
}

func NewCounter(name, help string) *Counter {
	validateMetricName(name)
	return &Counter{name: name, help: help}
}

// CounterVec 是带标签的计数器。
type CounterVec struct {
	name   string
	help   string
	labels []string
	mu     sync.Mutex
	values map[string]*counter
}

// NewCounterVec 创建计数器集合。
func NewCounterVec(name, help string, labels ...string) *CounterVec {
	validateMetricName(name)
	validateLabelNames(labels)
	return &CounterVec{name: name, help: help, labels: append([]string(nil), labels...), values: map[string]*counter{}}
}

// WithLabelValues 获取指定标签组合的计数器。
func (c *CounterVec) WithLabelValues(values ...string) *counter {
	return c.get(values)
}

func (c *CounterVec) get(values []string) *counter {
	if len(values) != len(c.labels) {
		panic("metrics: label count mismatch")
	}
	key := labelKey(c.labels, values)
	c.mu.Lock()
	defer c.mu.Unlock()
	if item := c.values[key]; item != nil {
		return item
	}
	item := &counter{}
	c.values[key] = item
	return item
}

func (c *CounterVec) metricName() string { return c.name }

func (c *CounterVec) write(buf *bytes.Buffer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s counter\n", c.name, c.help, c.name)
	for _, key := range sortedKeys(c.values) {
		labelText := formatLabelsFromKey(c.labels, key)
		fmt.Fprintf(buf, "%s%s %d\n", c.name, labelText, c.values[key].value.Load())
	}
}

// Counter 是单个计数器句柄。
type Counter = counter

// Inc 自增。
func (c *counter) add(value uint64) { c.value.Add(value) }

// ---- Gauge ----

// Gauge 是浮点仪表。
type Gauge struct {
	name        string
	help        string
	labels      []string
	labelValues []string
	value       atomic.Uint64
}

// NewGauge 创建仪表。
func NewGauge(name, help string) *Gauge {
	validateMetricName(name)
	return &Gauge{name: name, help: help}
}

// Set 设置值。
func (g *Gauge) metricName() string { return g.name }

func (g *Gauge) Set(value float64) { g.value.Store(math.Float64bits(value)) }

// Add 增加。
func (g *Gauge) Add(delta float64) {
	for {
		old := g.value.Load()
		current := math.Float64frombits(old)
		if g.value.CompareAndSwap(old, math.Float64bits(current+delta)) {
			return
		}
	}
}

// Inc 加一。
func (g *Gauge) Inc() { g.Add(1) }

// Dec 减一。
func (g *Gauge) Dec() { g.Add(-1) }

func (g *Gauge) write(buf *bytes.Buffer) {
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s gauge\n%s %s\n", g.name, g.help, g.name, g.name, formatFloat(g.Value()))
}

func (g *Gauge) writeSample(buf *bytes.Buffer) {
	labels := ""
	if len(g.labels) > 0 {
		labels = formatLabels(g.labels, g.labelValues)
	}
	fmt.Fprintf(buf, "%s%s %s\n", g.name, labels, formatFloat(g.Value()))
}

// GaugeVec 是带标签的仪表。
type GaugeVec struct {
	name   string
	help   string
	labels []string
	mu     sync.Mutex
	values map[string]*Gauge
}

// NewGaugeVec 创建带标签仪表。
func NewGaugeVec(name, help string, labels ...string) *GaugeVec {
	validateMetricName(name)
	validateLabelNames(labels)
	return &GaugeVec{name: name, help: help, labels: append([]string(nil), labels...), values: map[string]*Gauge{}}
}

// WithLabelValues 获取指定标签组合的仪表。
func (g *GaugeVec) WithLabelValues(values ...string) *Gauge {
	if len(values) != len(g.labels) {
		panic("metrics: label count mismatch")
	}
	key := labelKey(g.labels, values)
	g.mu.Lock()
	defer g.mu.Unlock()
	if item := g.values[key]; item != nil {
		return item
	}
	item := &Gauge{name: g.name, help: g.help, labels: g.labels, labelValues: append([]string(nil), values...)}
	g.values[key] = item
	return item
}

func (g *GaugeVec) write(buf *bytes.Buffer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s gauge\n", g.name, g.help, g.name)
	for _, key := range sortedKeys(g.values) {
		g.values[key].writeSample(buf)
	}
}

func formatLabels(labels, values []string) string {
	type pair struct{ name, value string }
	pairs := make([]pair, 0, len(labels))
	for i, label := range labels {
		pairs = append(pairs, pair{name: label, value: values[i]})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].name < pairs[j].name })
	var b strings.Builder
	b.WriteByte('{')
	for i, item := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(item.name)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(item.value))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// Value 返回当前值。
func (g *Gauge) Value() float64 { return math.Float64frombits(g.value.Load()) }

// ---- Histogram ----

type histogramSample struct {
	mu      sync.Mutex
	buckets []float64
	counts  []uint64
	count   uint64
	sum     float64
}

// HistogramVec 是带标签的直方图。
type HistogramVec struct {
	name    string
	help    string
	labels  []string
	buckets []float64
	mu      sync.Mutex
	values  map[string]*histogramSample
}

// NewHistogramVec 创建直方图集合。
func NewHistogramVec(name, help string, buckets []float64, labels ...string) *HistogramVec {
	validateMetricName(name)
	validateLabelNames(labels)
	if len(buckets) == 0 {
		buckets = DefBuckets
	}
	copied := append([]float64(nil), buckets...)
	sort.Float64s(copied)
	return &HistogramVec{name: name, help: help, labels: append([]string(nil), labels...),
		buckets: copied, values: map[string]*histogramSample{}}
}

// WithLabelValues 获取指定标签组合的直方图。
func (h *HistogramVec) WithLabelValues(values ...string) *Histogram {
	if len(values) != len(h.labels) {
		panic("metrics: label count mismatch")
	}
	key := labelKey(h.labels, values)
	h.mu.Lock()
	defer h.mu.Unlock()
	if item := h.values[key]; item != nil {
		return item
	}
	item := &histogramSample{buckets: h.buckets, counts: make([]uint64, len(h.buckets)+1)}
	h.values[key] = item
	return item
}

// Histogram 是单个直方图句柄。
type Histogram = histogramSample

// Observe 记录一次观测。
func (h *histogramSample) Observe(value float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	h.sum += value
	for i, boundary := range h.buckets {
		if value <= boundary {
			h.counts[i]++
		}
	}
	h.counts[len(h.counts)-1]++ // +Inf
}

func (h *HistogramVec) metricName() string { return h.name }

func (h *HistogramVec) write(buf *bytes.Buffer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintf(buf, "# HELP %s %s\n# TYPE %s histogram\n", h.name, h.help, h.name)
	for _, key := range sortedKeys(h.values) {
		sample := h.values[key]
		sample.mu.Lock()
		baseLabels := formatLabelsFromKey(h.labels, key)
		for i, boundary := range h.buckets {
			labels := mergeLabels(baseLabels, "le", formatFloat(boundary))
			fmt.Fprintf(buf, "%s_bucket%s %d\n", h.name, labels, sample.counts[i])
		}
		labels := mergeLabels(baseLabels, "le", "+Inf")
		fmt.Fprintf(buf, "%s_bucket%s %d\n", h.name, labels, sample.counts[len(sample.counts)-1])
		fmt.Fprintf(buf, "%s_sum%s %s\n", h.name, baseLabels, formatFloat(sample.sum))
		fmt.Fprintf(buf, "%s_count%s %d\n", h.name, baseLabels, sample.count)
		sample.mu.Unlock()
	}
}

func labelKey(labels, values []string) string {
	var b strings.Builder
	for i, label := range labels {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(label)
		b.WriteByte('=')
		b.WriteString(values[i])
	}
	return b.String()
}

func formatLabelsFromKey(labels []string, key string) string {
	parts := strings.Split(key, "\x00")
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == "") {
		return ""
	}
	type pair struct{ name, value string }
	pairs := make([]pair, 0, len(parts))
	for _, part := range parts {
		name, value, _ := strings.Cut(part, "=")
		pairs = append(pairs, pair{name: name, value: value})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].name < pairs[j].name })
	var b strings.Builder
	b.WriteByte('{')
	for i, item := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(item.name)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(item.value))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func mergeLabels(base, name, value string) string {
	if base == "" {
		return "{" + name + `="` + escapeLabel(value) + `"}`
	}
	return base[:len(base)-1] + "," + name + `="` + escapeLabel(value) + `"}`
}

func escapeLabel(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	return strings.ReplaceAll(value, `"`, `\"`)
}

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}
