package signature

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/httpx"
)

func setup() (*httpx.Router, *StaticKeyStore, *MemoryNonceStore, *Signer) {
	keys, _ := NewStaticKeyStore(map[string]string{"client-1": strings.Repeat("s", 32)})
	nonces := NewMemoryNonceStore(0)
	signer, _ := NewSigner("client-1", strings.Repeat("s", 32))
	verifier, _ := HMACVerifier(VerifierOptions{Keys: keys, Nonces: nonces})
	router := httpx.NewRouter()
	router.POST("/api/orders", func(c *httpx.Ctx) error {
		var payload struct {
			Name string `json:"name" validate:"required"`
		}
		if err := c.Bind(&payload); err != nil {
			return err
		}
		return c.OK(payload)
	}, verifier)
	return router, keys, nonces, signer
}

func signedRequest(t *testing.T, signer *Signer, method, target, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if err := signer.Sign(req, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return req
}

func TestSignAndVerify(t *testing.T) {
	router, _, _, signer := setup()
	body := `{"name":"alice"}`
	req := signedRequest(t, signer, http.MethodPost, "/api/orders", body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alice") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSignRequestRestoresBody(t *testing.T) {
	router, _, _, signer := setup()
	req := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{"name":"bob"}`))
	if err := signer.SignRequest(req); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "bob") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTamperAndReplay(t *testing.T) {
	router, _, _, signer := setup()
	req := signedRequest(t, signer, http.MethodPost, "/api/orders", `{"name":"alice"}`)
	req.Body = io.NopCloser(strings.NewReader(`{"name":"mallory"}`))
	req.ContentLength = int64(len(`{"name":"mallory"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered status = %d", rec.Code)
	}

	req = signedRequest(t, signer, http.MethodPost, "/api/orders", `{"name":"alice"}`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first status = %d body=%s", rec.Code, rec.Body.String())
	}
	// 重放同一请求（同一 nonce）。
	req2 := signedRequest(t, signer, http.MethodPost, "/api/orders", `{"name":"alice"}`)
	// 手动复用上一请求的 nonce 头。
	for _, name := range []string{HeaderKeyID, HeaderTimestamp, HeaderNonce, HeaderSignature} {
		req2.Header.Set(name, req.Header.Get(name))
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req2)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replay status = %d", rec.Code)
	}
}

func TestMissingAndExpired(t *testing.T) {
	router, _, _, _ := setup()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(`{}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing status = %d", rec.Code)
	}

	now := time.Now()
	oldSigner, _ := NewSigner("client-1", strings.Repeat("s", 32), WithSignerClock(func() time.Time { return now.Add(-time.Hour) }))
	req := signedRequest(t, oldSigner, http.MethodPost, "/api/orders", `{}`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired status = %d", rec.Code)
	}

	badSigner, _ := NewSigner("unknown", strings.Repeat("s", 32))
	req = signedRequest(t, badSigner, http.MethodPost, "/api/orders", `{}`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown key status = %d", rec.Code)
	}
}

func TestQueryOrderIndependence(t *testing.T) {
	router, _, _, signer := setup()
	// 注册 GET 路由使用同一 verifier。
	verifier, _ := HMACVerifier(VerifierOptions{Keys: mustKeys(), Nonces: NewMemoryNonceStore(0)})
	router.GET("/api/search", func(c *httpx.Ctx) error { return c.OK(nil) }, verifier)
	req := signedRequest(t, signer, http.MethodGet, "/api/search?a=1&b=2", "")
	req.URL.RawQuery = "b=2&a=1"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reordered query status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func mustKeys() *StaticKeyStore {
	keys, _ := NewStaticKeyStore(map[string]string{"client-1": strings.Repeat("s", 32)})
	return keys
}

func TestBodyLimit(t *testing.T) {
	keys := mustKeys()
	verifier, _ := HMACVerifier(VerifierOptions{Keys: keys, Nonces: NewMemoryNonceStore(0), MaxBodyBytes: 4})
	router := httpx.NewRouter()
	router.POST("/x", func(c *httpx.Ctx) error { return c.OK(nil) }, verifier)
	signer, _ := NewSigner("client-1", strings.Repeat("s", 32))
	req := signedRequest(t, signer, http.MethodPost, "/x", `{"long":"body"}`)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestCustomHeaders(t *testing.T) {
	keys := mustKeys()
	headers := HeaderNames{KeyID: "X-Api-Key", Timestamp: "X-Api-Ts", Nonce: "X-Api-Nonce", Signature: "X-Api-Sign"}
	verifier, _ := HMACVerifier(VerifierOptions{Keys: keys, Nonces: NewMemoryNonceStore(0), Headers: headers})
	router := httpx.NewRouter()
	router.POST("/x", func(c *httpx.Ctx) error { return c.OK(nil) }, verifier)
	signer, _ := NewSigner("client-1", strings.Repeat("s", 32), WithSignerHeaders(headers))
	req := signedRequest(t, signer, http.MethodPost, "/x", `{}`)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if req.Header.Get("X-Api-Sign") == "" {
		t.Fatal("custom signature header missing")
	}
}

func TestKeyRotation(t *testing.T) {
	keys := mustKeys()
	verifier, _ := HMACVerifier(VerifierOptions{Keys: keys, Nonces: NewMemoryNonceStore(0)})
	router := httpx.NewRouter()
	router.POST("/x", func(c *httpx.Ctx) error { return c.OK(nil) }, verifier)
	oldSigner, _ := NewSigner("client-1", strings.Repeat("s", 32))
	req := signedRequest(t, oldSigner, http.MethodPost, "/x", `{}`)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("old key status = %d", rec.Code)
	}
	if err := keys.Set("client-2", strings.Repeat("n", 32)); err != nil {
		t.Fatal(err)
	}
	newSigner, _ := NewSigner("client-2", strings.Repeat("n", 32))
	req = signedRequest(t, newSigner, http.MethodPost, "/x", `{}`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("new key status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestNonceStores(t *testing.T) {
	memory := NewMemoryNonceStore(10)
	ok, err := memory.Use(context.Background(), "n1", time.Minute)
	if err != nil || !ok {
		t.Fatalf("first = %v %v", ok, err)
	}
	ok, _ = memory.Use(context.Background(), "n1", time.Minute)
	if ok {
		t.Fatal("second use should fail")
	}
	time.Sleep(20 * time.Millisecond)
	ok, _ = memory.Use(context.Background(), "n2", time.Millisecond)
	_ = ok
	time.Sleep(5 * time.Millisecond)
	ok, _ = memory.Use(context.Background(), "n2", time.Minute)
	if !ok {
		t.Fatal("expired nonce should be usable")
	}

	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	redisStore := NewRedisNonceStore(rdb, "sig:")
	ok, err = redisStore.Use(context.Background(), "r1", time.Minute)
	if err != nil || !ok {
		t.Fatalf("redis first = %v %v", ok, err)
	}
	ok, _ = redisStore.Use(context.Background(), "r1", time.Minute)
	if ok {
		t.Fatal("redis replay should fail")
	}
}

func TestValidation(t *testing.T) {
	if _, err := NewSigner("", "1234567890123456"); err == nil {
		t.Fatal("empty key should fail")
	}
	if _, err := NewSigner("k", "short"); err == nil {
		t.Fatal("short secret should fail")
	}
	if _, err := NewStaticKeyStore(map[string]string{"k": "short"}); err == nil {
		t.Fatal("short store secret should fail")
	}
	if _, err := HMACVerifier(VerifierOptions{}); err == nil {
		t.Fatal("missing key store should fail")
	}
	if _, err := HMACVerifier(VerifierOptions{Keys: mustKeys(), Headers: HeaderNames{KeyID: "X"}}); err != nil {
		t.Fatalf("partially empty headers should be normalized: %v", err)
	}
	if _, err := HMACVerifier(VerifierOptions{Keys: mustKeys(), Headers: HeaderNames{
		KeyID: "X", Timestamp: "X", Nonce: "N", Signature: "S",
	}}); err == nil {
		t.Fatal("duplicate headers should fail")
	}
}

func TestConcurrentSignVerify(t *testing.T) {
	router, _, _, signer := setup()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				req := signedRequest(t, signer, http.MethodPost, "/api/orders", `{"name":"x"}`)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("status = %d", rec.Code)
					return
				}
			}
		}()
	}
	wg.Wait()
}
