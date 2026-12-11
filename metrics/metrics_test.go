package metrics_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/metrics"
)

func newMetrics(t *testing.T) *metrics.Metrics {
	t.Helper()
	m := metrics.New("testapp")
	if m == nil {
		t.Fatal("nil metrics")
	}
	return m
}

func TestHTTPMetricsRecorded(t *testing.T) {
	m := newMetrics(t)
	r := httpx.NewRouter()
	r.Use(middleware.Metrics(m))
	r.GET("/api/v1/users/{id}", func(c *httpx.Ctx) error { return c.OK("hi") })

	ts := httptest.NewServer(r)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/v1/users/42")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`testapp_http_requests_total{method="GET",route="GET /api/v1/users/{id}",status="200"}`,
		"testapp_http_request_duration_seconds",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q\nbody:\n%s", want, body)
		}
	}
}

func TestHTTPMetricsUnmatchedRoute(t *testing.T) {
	m := newMetrics(t)
	r := httpx.NewRouter()
	r.Use(middleware.Metrics(m))
	r.GET("/known", func(c *httpx.Ctx) error { return c.OK(nil) })
	ts := httptest.NewServer(r)
	defer ts.Close()

	resp, _ := http.Get(ts.URL + "/nope")
	resp.Body.Close()

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `route="unmatched"`) {
		t.Fatalf("unmatched route not labeled:\n%s", rec.Body.String())
	}
}

func TestRecordGRPCAndWS(t *testing.T) {
	m := newMetrics(t)
	m.RecordGRPC("/pkg.Svc/Method", "OK", 10*time.Millisecond)
	m.SetWSConns(3)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `grpc_requests_total{code="OK",method="/pkg.Svc/Method"}`) {
		t.Fatalf("grpc metric missing:\n%s", body)
	}
	if !strings.Contains(body, "ws_connections 3") {
		t.Fatalf("ws gauge missing:\n%s", body)
	}
}

func TestBuildInfo(t *testing.T) {
	m := metrics.New("test")
	m.SetBuildInfo("1.2.3", "abc123")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_build_info{commit="abc123",go_version="`) {
		t.Fatalf("build info metric missing:\n%s", body)
	}
}

func TestNamespaceSanitized(t *testing.T) {
	m := metrics.New("my-app.v1")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "my_app_v1_http_requests_total") {
		t.Fatalf("namespace not sanitized:\n%s", rec.Body.String())
	}
}

func TestExpositionMetricNames(t *testing.T) {
	m := metrics.New("my-app")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	nameRE := regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := strings.Fields(line)[0]
		if i := strings.IndexAny(name, "{"); i >= 0 {
			name = name[:i]
		}
		if !nameRE.MatchString(name) {
			t.Fatalf("invalid metric name %q", name)
		}
		start := strings.IndexByte(line, '{')
		end := strings.IndexByte(line, '}')
		if start < 0 || end <= start {
			continue
		}
		for _, label := range strings.Split(line[start+1:end], ",") {
			key, _, ok := strings.Cut(strings.TrimSpace(label), "=")
			if !ok || !nameRE.MatchString(key) {
				t.Fatalf("invalid label name %q in %q", key, line)
			}
		}
	}
}

func TestExpositionTypesPresent(t *testing.T) {
	m := metrics.New("app")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	types := map[string]bool{}
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, "# TYPE ") {
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				types[fields[2]] = true
			}
		}
	}
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name := strings.Fields(line)[0]
		if i := strings.IndexByte(name, '{'); i >= 0 {
			name = name[:i]
		}
		base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_sum"), "_count")
		if !types[name] && !types[base] {
			t.Fatalf("sample %q has no TYPE declaration", name)
		}
	}
}

func TestExpositionHelpNonEmpty(t *testing.T) {
	m := metrics.New("app")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if !strings.HasPrefix(line, "# HELP ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			t.Fatalf("empty HELP: %q", line)
		}
	}
}

func TestExpositionSampleValues(t *testing.T) {
	m := metrics.New("app")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed sample: %q", line)
		}
		if _, err := strconv.ParseFloat(fields[1], 64); err != nil {
			t.Fatalf("invalid value in %q: %v", line, err)
		}
	}
}

func TestExpositionNoDuplicateHeaders(t *testing.T) {
	m := metrics.New("app")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	help := map[string]bool{}
	types := map[string]bool{}
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		var seen map[string]bool
		switch {
		case strings.HasPrefix(line, "# HELP "):
			seen = help
		case strings.HasPrefix(line, "# TYPE "):
			seen = types
		default:
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			t.Fatalf("malformed header: %q", line)
		}
		if seen[fields[2]] {
			t.Fatalf("duplicate header for %q: %q", fields[2], line)
		}
		seen[fields[2]] = true
	}
}

func TestExpositionConcurrent(t *testing.T) {
	m := metrics.New("app")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			m.RecordHTTP("GET", "/x", "200", time.Millisecond)
			m.RecordAuthEvent("password_weak")
			m.RecordCacheHit()
			m.RecordDBQuery(time.Millisecond, false, nil)
		}
	}()
	for i := 0; i < 20; i++ {
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	}
	<-done
}

func TestCustomMetrics(t *testing.T) {
	m := metrics.New("app")
	orders := m.RegisterCounter("orders_total", "Business orders.")
	orders.Add(3)
	m.RegisterGauge("queue_depth", "Queue depth.").Set(7)
	m.RegisterHistogram("order_latency", "Order latency.", 0.1, 0.5, 1).WithLabelValues().Observe(0.2)
	m.RegisterHistogramVec("payment_latency", "Payment latency.", []float64{0.1, 1}, "provider").WithLabelValues("stripe").Observe(0.3)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "app_orders_total 3") || !strings.Contains(body, "app_queue_depth 7") ||
		!strings.Contains(body, "app_order_latency_bucket") ||
		!strings.Contains(body, `app_payment_latency_bucket{provider="stripe"`) {
		t.Fatalf("custom metrics missing:\n%s", body)
	}
}

func TestDuplicateCustomMetricPanics(t *testing.T) {
	m := metrics.New("app")
	m.RegisterCounter("orders_total", "Orders.")
	defer func() {
		if recover() == nil {
			t.Fatal("expected duplicate custom metric panic")
		}
	}()
	m.RegisterCounter("orders_total", "Orders again.")
}

func TestInvalidMetricNamesPanic(t *testing.T) {
	for name, fn := range map[string]func(){
		"metric": func() { metrics.NewCounter("bad-name", "x") },
		"label":  func() { metrics.NewCounterVec("good_name", "x", "bad-label") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("%s should panic", name)
				}
			}()
			fn()
		}()
	}
}
