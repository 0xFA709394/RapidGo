package middleware_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestAccessLogProxyTrust(t *testing.T) {
	for _, tt := range []struct {
		name       string
		trustProxy bool
		wantIP     string
	}{
		{name: "direct", trustProxy: false, wantIP: "198.51.100.10"},
		{name: "trusted proxy", trustProxy: true, wantIP: "192.0.2.50"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&output, nil))
			handler := middleware.RequestID(logger)(middleware.AccessLogWithOptions(logger,
				middleware.AccessLogOptions{TrustProxy: tt.trustProxy})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			})))
			request := httptest.NewRequest(http.MethodGet, "/orders", nil)
			request.RemoteAddr = "198.51.100.10:4321"
			request.Header.Set("X-Forwarded-For", "192.0.2.50")
			handler.ServeHTTP(httptest.NewRecorder(), request)

			var entry map[string]any
			for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
				var record map[string]any
				if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == "access" {
					entry = record
				}
			}
			if entry == nil || entry["client_ip"] != tt.wantIP {
				t.Fatalf("access log = %#v, raw = %s", entry, output.String())
			}
		})
	}
}
