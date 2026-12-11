package oauth2

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeProvider struct {
	srv        *httptest.Server
	tokenForm  url.Values
	tokenAuth  string
	userAuth   string
	tokenCalls int
	mu         sync.Mutex
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	fp := &fakeProvider{}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		fp.mu.Lock()
		fp.tokenForm = form
		fp.tokenAuth = r.Header.Get("Authorization")
		fp.tokenCalls++
		fp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-1","token_type":"Bearer","refresh_token":"rt-1","expires_in":3600,"scope":"openid email","id_token":"id-1"}`))
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		fp.userAuth = r.Header.Get("Authorization")
		fp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sub":"123","name":"Alice","email":"alice@example.com","email_verified":true,"picture":"https://example.com/a.png"}`))
	})
	fp.srv = httptest.NewServer(mux)
	t.Cleanup(fp.srv.Close)
	return fp
}

func testClient(t *testing.T, fp *fakeProvider, opts func(*Config)) *Client {
	t.Helper()
	cfg := Config{
		ClientID:     "client",
		ClientSecret: "secret",
		AuthURL:      fp.srv.URL + "/authorize",
		TokenURL:     fp.srv.URL + "/token",
		UserInfoURL:  fp.srv.URL + "/userinfo",
		RedirectURL:  "https://app.example/callback",
		Scopes:       []string{"openid", "email"},
	}
	if opts != nil {
		opts(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAuthCodeURL(t *testing.T) {
	fp := newFakeProvider(t)
	c := testClient(t, fp, nil)
	raw, err := c.AuthCodeURL(context.Background(), AuthOptions{
		ReturnURL: "/dashboard",
		Prompt:    "consent",
		LoginHint: "alice@example.com",
		Extra:     map[string]string{"access_type": "offline", "state": "evil", "redirect_uri": "https://evil.example", "code_challenge": "evil"},
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/authorize" {
		t.Fatalf("path = %s", u.Path)
	}
	q := u.Query()
	for k, want := range map[string]string{
		"response_type":         "code",
		"client_id":             "client",
		"redirect_uri":          "https://app.example/callback",
		"scope":                 "openid email",
		"prompt":                "consent",
		"login_hint":            "alice@example.com",
		"access_type":           "offline",
		"code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}
	if len(q.Get("state")) != 64 || len(q.Get("nonce")) != 32 {
		t.Fatalf("state/nonce = %q / %q", q.Get("state"), q.Get("nonce"))
	}
	if challenge := q.Get("code_challenge"); len(challenge) != 43 {
		t.Fatalf("challenge = %q", challenge)
	}
	if q.Get("code_verifier") != "" {
		t.Fatal("verifier must not leak into auth url")
	}

	raw2, _ := c.AuthCodeURL(context.Background(), AuthOptions{})
	u2, _ := url.Parse(raw2)
	if u2.Query().Get("state") == q.Get("state") {
		t.Fatal("state must be unique per request")
	}

	for _, bad := range []string{"https://evil.example/x", "//evil.example", "dashboard", "javascript:alert(1)", "/\\evil"} {
		if _, err := c.AuthCodeURL(context.Background(), AuthOptions{ReturnURL: bad}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("return url %q error = %v", bad, err)
		}
	}
}

func TestCallbackFlow(t *testing.T) {
	fp := newFakeProvider(t)
	c := testClient(t, fp, nil)
	auth := authURL(t, c)
	state := auth.Query().Get("state")

	res, err := c.Callback(context.Background(), "code-1", state)
	if err != nil {
		t.Fatal(err)
	}
	if res.Token.AccessToken != "at-1" || res.Token.RefreshToken != "rt-1" || res.Token.IDToken != "id-1" {
		t.Fatalf("token = %+v", res.Token)
	}
	if res.Token.ExpiresAt.Before(time.Now().Add(50 * time.Minute)) {
		t.Fatalf("expires at = %v", res.Token.ExpiresAt)
	}
	if res.User.ID != "123" || res.User.Name != "Alice" || res.User.Email != "alice@example.com" || !res.User.EmailVerified {
		t.Fatalf("user = %+v", res.User)
	}
	if res.User.AvatarURL != "https://example.com/a.png" {
		t.Fatalf("avatar = %q", res.User.AvatarURL)
	}
	if res.ReturnURL != "/dashboard" {
		t.Fatalf("return url = %q", res.ReturnURL)
	}

	form := fp.tokenForm
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "code-1" ||
		form.Get("redirect_uri") != "https://app.example/callback" || form.Get("client_id") != "client" ||
		form.Get("client_secret") != "secret" {
		t.Fatalf("token form = %v", form)
	}
	verifier := form.Get("code_verifier")
	if len(verifier) != 64 {
		t.Fatalf("verifier = %q", verifier)
	}
	sum := sha256.Sum256([]byte(verifier))
	if got := base64.RawURLEncoding.EncodeToString(sum[:]); got != auth.Query().Get("code_challenge") {
		t.Fatalf("verifier/challenge mismatch: %q vs %q", got, auth.Query().Get("code_challenge"))
	}
	if fp.userAuth != "Bearer at-1" {
		t.Fatalf("userinfo auth = %q", fp.userAuth)
	}

	// state 一次性消费。
	if _, err := c.Callback(context.Background(), "code-1", state); !errors.Is(err, ErrState) {
		t.Fatalf("replayed callback = %v", err)
	}
}

func authURL(t *testing.T, c *Client) *url.URL {
	t.Helper()
	raw, err := c.AuthCodeURL(context.Background(), AuthOptions{ReturnURL: "/dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestBasicAuthStyle(t *testing.T) {
	fp := newFakeProvider(t)
	c := testClient(t, fp, func(cfg *Config) { cfg.AuthStyle = AuthStyleBasic })
	auth := authURL(t, c)
	if _, _, err := c.Exchange(context.Background(), "code", auth.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(fp.tokenAuth, "Basic ") {
		t.Fatalf("auth header = %q", fp.tokenAuth)
	}
	if fp.tokenForm.Get("client_secret") != "" {
		t.Fatal("basic style must not put secret in form")
	}
}

func TestRefresh(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ = url.ParseQuery(string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-2","token_type":"Bearer","expires_in":60}`))
	}))
	defer srv.Close()
	c, err := New(Config{
		ClientID: "client", ClientSecret: "secret",
		AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token",
		RedirectURL: "https://app.example/cb",
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := c.Refresh(context.Background(), "rt-1")
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "at-2" {
		t.Fatalf("token = %+v", token)
	}
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt-1" ||
		form.Get("client_id") != "client" || form.Get("client_secret") != "secret" {
		t.Fatalf("form = %v", form)
	}
	if _, err := c.Refresh(context.Background(), " "); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("empty refresh error = %v", err)
	}
}

func TestCallbackProviderError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"code expired"}`))
	}))
	defer srv.Close()
	c, err := New(Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token",
		RedirectURL: "https://app.example/cb",
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := authURL(t, c)
	_, _, err = c.Exchange(context.Background(), "bad", auth.Query().Get("state"))
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "invalid_grant" || pe.Status != http.StatusBadRequest {
		t.Fatalf("error = %#v", err)
	}
	if !errors.Is(err, ErrProvider) {
		t.Fatal("error should unwrap to ErrProvider")
	}
}

func TestStateExpiryAndMissing(t *testing.T) {
	fp := newFakeProvider(t)
	c := testClient(t, fp, func(cfg *Config) { cfg.StateTTL = 10 * time.Millisecond })
	auth := authURL(t, c)
	time.Sleep(20 * time.Millisecond)
	if _, _, err := c.Exchange(context.Background(), "code", auth.Query().Get("state")); !errors.Is(err, ErrState) {
		t.Fatalf("expired state = %v", err)
	}
	for _, in := range [][2]string{{"", "x"}, {"code", ""}} {
		if _, _, err := c.Exchange(context.Background(), in[0], in[1]); !errors.Is(err, ErrState) {
			t.Fatalf("invalid input %v = %v", in, err)
		}
	}
}

func TestUserInfoErrorsAndMapper(t *testing.T) {
	var userBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			_, _ = w.Write([]byte(`{"access_token":"at","token_type":"Bearer"}`))
			return
		}
		_, _ = w.Write([]byte(userBody))
	}))
	defer srv.Close()
	cfg := Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo",
		RedirectURL: "https://app.example/cb",
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	userBody = `{"name":"no id"}`
	auth := authURL(t, c)
	if _, err := c.Callback(context.Background(), "code", auth.Query().Get("state")); !errors.Is(err, ErrUserInfo) {
		t.Fatalf("missing id error = %v", err)
	}

	userBody = `{"sub":"9","login":"bob"}`
	c, _ = New(Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token", UserInfoURL: srv.URL + "/userinfo",
		RedirectURL: "https://app.example/cb",
		UserInfoMapper: func(body []byte) (*UserInfo, error) {
			var m map[string]string
			if err := json.Unmarshal(body, &m); err != nil {
				return nil, err
			}
			return &UserInfo{ID: "custom-" + m["sub"], Username: m["login"]}, nil
		},
	})
	auth = authURL(t, c)
	res, err := c.Callback(context.Background(), "code", auth.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != "custom-9" || res.User.Username != "bob" {
		t.Fatalf("custom mapper user = %+v", res.User)
	}
}

func TestTokenFormEncodedFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = w.Write([]byte("access_token=tok&token_type=bearer&expires_in=60"))
	}))
	defer srv.Close()
	c, err := New(Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: srv.URL + "/authorize", TokenURL: srv.URL + "/token",
		RedirectURL: "https://app.example/cb",
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := authURL(t, c)
	token, _, err := c.Exchange(context.Background(), "code", auth.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "tok" || token.ExpiresIn != 60 {
		t.Fatalf("token = %+v", token)
	}
}

func TestConfigValidation(t *testing.T) {
	base := Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: "https://p/auth", TokenURL: "https://p/token",
		RedirectURL: "https://app/cb",
	}
	cases := []func(*Config){
		func(c *Config) { c.ClientID = "" },
		func(c *Config) { c.AuthURL = "ftp://p/auth" },
		func(c *Config) { c.TokenURL = "" },
		func(c *Config) { c.RedirectURL = "relative" },
		func(c *Config) { c.UserInfoURL = "bad" },
		func(c *Config) { c.StateTTL = 2 * time.Hour },
		func(c *Config) { c.ClientSecret = ""; c.DisablePKCE = true },
	}
	for i, mutate := range cases {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("case %d error = %v", i, err)
		}
	}
	if _, err := New(base); err != nil {
		t.Fatalf("valid config: %v", err)
	}
}

func TestPresets(t *testing.T) {
	gh := GitHub("id", "secret", "https://app/cb")
	if gh.AuthURL == "" || gh.TokenURL == "" || gh.UserInfoURL == "" || len(gh.Scopes) == 0 {
		t.Fatalf("github preset = %+v", gh)
	}
	google := Google("id", "secret", "https://app/cb")
	if !strings.Contains(google.AuthURL, "google") || !strings.Contains(google.TokenURL, "google") {
		t.Fatalf("google preset = %+v", google)
	}
	if _, err := New(gh); err != nil {
		t.Fatal(err)
	}
	if _, err := New(google); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentAuthURLs(t *testing.T) {
	fp := newFakeProvider(t)
	c := testClient(t, fp, nil)
	const n = 30
	states := make(chan string, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := c.AuthCodeURL(context.Background(), AuthOptions{ReturnURL: "/dashboard"})
			if err != nil {
				errs <- err
				return
			}
			u, err := url.Parse(raw)
			if err != nil {
				errs <- err
				return
			}
			states <- u.Query().Get("state")
		}()
	}
	wg.Wait()
	close(states)
	close(errs)
	for err := range errs {
		t.Fatalf("auth url: %v", err)
	}
	seen := map[string]bool{}
	for s := range states {
		if seen[s] {
			t.Fatalf("duplicate state %s", s)
		}
		seen[s] = true
	}
	if len(seen) != n {
		t.Fatalf("states = %d", len(seen))
	}
}
