package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
)

func fixedManager(t *testing.T, code string, opts Options) *Manager {
	t.Helper()
	if opts.Generator == nil {
		opts.Generator = func(int) (string, error) { return code, nil }
	}
	m, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestGenerateAndVerifyOnce(t *testing.T) {
	m := fixedManager(t, "aB12", Options{})
	ch, err := m.Generate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ch.ID == "" || len(ch.ImagePNG) == 0 {
		t.Fatalf("challenge = %+v", ch)
	}
	img, err := png.Decode(bytes.NewReader(ch.ImagePNG))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 180 || b.Dy() != 64 {
		t.Fatalf("image size = %dx%d", b.Dx(), b.Dy())
	}
	if !ch.ExpiresAt.After(time.Now()) {
		t.Fatalf("expires at = %v", ch.ExpiresAt)
	}
	if !bytes.HasPrefix([]byte(ch.DataURL()), []byte("data:image/png;base64,")) {
		t.Fatalf("data url = %q", ch.DataURL())
	}

	// 大小写不敏感且忽略空白。
	if err := m.Verify(context.Background(), ch.ID, " a b 1 2 "); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// 一次性消费：第二次必须失败。
	if err := m.Verify(context.Background(), ch.ID, "AB12"); !errors.Is(err, ErrExpired) {
		t.Fatalf("second verify = %v, want ErrExpired", err)
	}
}

func TestVerifyMismatchConsumesChallenge(t *testing.T) {
	m := fixedManager(t, "AB12", Options{})
	ch, err := m.Generate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(context.Background(), ch.ID, "ZZZZ"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("verify = %v, want ErrMismatch", err)
	}
	if err := m.Verify(context.Background(), ch.ID, "AB12"); !errors.Is(err, ErrExpired) {
		t.Fatalf("challenge should be consumed after mismatch, got %v", err)
	}
}

func TestVerifyExpired(t *testing.T) {
	m := fixedManager(t, "AB12", Options{TTL: 20 * time.Millisecond})
	ch, err := m.Generate(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if err := m.Verify(context.Background(), ch.ID, "AB12"); !errors.Is(err, ErrExpired) {
		t.Fatalf("verify = %v, want ErrExpired", err)
	}
}

func TestVerifyEmptyAndUnknown(t *testing.T) {
	m := fixedManager(t, "AB12", Options{})
	for _, id := range []string{"", "  ", "unknown"} {
		if err := m.Verify(context.Background(), id, "AB12"); !errors.Is(err, ErrExpired) {
			t.Fatalf("verify(%q) = %v", id, err)
		}
	}
}

func TestHTTPHandler(t *testing.T) {
	m := fixedManager(t, "AB12", Options{TTL: 90 * time.Second})
	r := httpx.NewRouter()
	r.GET("/captcha", m.Handler())

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/captcha", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache control = %q", got)
	}
	var env struct {
		Code int           `json:"code"`
		Msg  string        `json:"msg"`
		Data HTTPChallenge `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v\n%s", err, rec.Body.String())
	}
	if env.Code != 0 || env.Data.CaptchaID == "" || env.Data.ExpiresIn != 90 {
		t.Fatalf("envelope = %+v", env)
	}
	if len(env.Data.Image) < 22 || env.Data.Image[:22] != "data:image/png;base64," {
		t.Fatalf("image = %q", env.Data.Image)
	}
	if err := m.Verify(context.Background(), env.Data.CaptchaID, "AB12"); err != nil {
		t.Fatalf("verify generated challenge: %v", err)
	}
}

func TestVerifyHTTPMapping(t *testing.T) {
	m := fixedManager(t, "AB12", Options{})
	r := httpx.NewRouter()
	r.GET("/verify", func(c *httpx.Ctx) error {
		return m.VerifyHTTP(c, c.Query("id"), c.Query("answer"))
	})
	ch, err := m.Generate(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	call := func(answer string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/verify?id="+url.QueryEscape(ch.ID)+"&answer="+url.QueryEscape(answer), nil))
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, body := call("AB12"); code != http.StatusOK || body["code"].(float64) != 0 {
		t.Fatalf("correct answer: status=%d body=%v", code, body)
	}
	ch2, _ := m.Generate(context.Background())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/verify?id="+url.QueryEscape(ch2.ID)+"&answer=ZZZZ", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong answer status = %d", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("invalid captcha")) {
		t.Fatalf("wrong answer body = %s", rec.Body.String())
	}
}

func TestConcurrentVerify(t *testing.T) {
	m := fixedManager(t, "AB12", Options{})
	const n = 50
	ids := make([]string, n)
	for i := range ids {
		ch, err := m.Generate(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = ch.ID
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			errs <- m.Verify(context.Background(), id, "ab12")
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent verify: %v", err)
		}
	}
}

func TestNewValidation(t *testing.T) {
	cases := map[string]Options{
		"short length":   {Length: 2},
		"long length":    {Length: 11},
		"small scale":    {CharScale: 2},
		"large scale":    {CharScale: 13},
		"small width":    {Width: 100},
		"small height":   {Height: 40},
		"short alphabet": {Alphabet: "ABC"},
		"bad alphabet":   {Alphabet: "AB!@#$%^"},
		"long ttl":       {TTL: 2 * time.Hour},
		"negative noise": {NoiseLines: -1},
	}
	for name, opts := range cases {
		if _, err := New(opts); err == nil {
			t.Fatalf("%s: expected error", name)
		}
	}
	// 自定义 Generator 必须返回与 Length 一致的字符数，避免渲染越界。
	m := fixedManager(t, "ABCDEFGHIJ", Options{})
	if _, err := m.Generate(context.Background()); err == nil {
		t.Fatal("generator with wrong length should fail")
	}
}
