package metrics_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
)

func BenchmarkRecordHTTP(b *testing.B) {
	m := metrics.New("bench")
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			m.RecordHTTP("GET", "/orders/{id}", "200", time.Millisecond)
		}
	})
}

func BenchmarkExposition(b *testing.B) {
	m := metrics.New("bench")
	for i := 0; i < 100; i++ {
		m.RecordHTTP("GET", "/orders/{id}", "200", time.Millisecond)
	}
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		m.Handler().ServeHTTP(rec, req)
	}
}
