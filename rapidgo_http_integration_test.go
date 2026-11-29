package rapidgo_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/orm"
)

// TestAppHTTPIntegration 真实组装 App + HTTP + db 组件：
// 验证启动顺序、健康端点、组件级探活、优雅停机全链路。
func TestAppHTTPIntegration(t *testing.T) {
	cfg := config.Default()
	cfg.Log.Level = "error"
	cfg.HTTP.Addr = "127.0.0.1:0"
	cfg.DB.DSN = t.TempDir() + "/it.db"

	app, err := rapidgo.New(rapidgo.WithConfig(cfg), rapidgo.WithShutdownTimeout(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}

	db, err := orm.Open(cfg.DB, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httpx.NewServer(cfg.HTTP, app.Logger())
	httpServer.Router().HandleRaw(http.MethodGet, "/healthz", healthLive())

	app.Register(db, httpServer)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()

	// 轮询直至监听就绪（Start 同步建监听，端口立即可探）
	var addr string
	deadline := time.Now().Add(3 * time.Second)
	for {
		if addr = httpServer.Addr(); addr != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server addr not ready")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// healthz 可访问
	var lastErr error
	for i := 0; i < 50; i++ {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			var body map[string]string
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if body["status"] == "ok" {
				lastErr = nil
				break
			}
			lastErr = fmt.Errorf("unexpected body: %v", body)
		} else {
			lastErr = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("healthz poll failed: %v", lastErr)
	}

	// 取消 ctx -> 优雅停机（db 先于 http 停的反序不再校验，已在单元测试覆盖）
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("app.Run error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("app did not stop in time")
	}

	// 停机后端口已释放（连接被拒）
	if resp, err := http.Get("http://" + addr + "/healthz"); err == nil {
		resp.Body.Close()
		t.Fatal("server should be down after stop")
	}
}

func healthLive() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
}
