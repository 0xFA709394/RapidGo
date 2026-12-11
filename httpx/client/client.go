// Package client 提供服务间 JSON HTTP 调用，包含超时、有限重试、请求 ID 和 OTel 传播。
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/rapidgo/rapidgo/bulkhead"
	"github.com/rapidgo/rapidgo/circuitbreaker"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Options 控制 Client 的默认请求行为。零值使用默认值。
type Options struct {
	Timeout          time.Duration
	MaxAttempts      int
	InitialBackoff   time.Duration
	MaxBackoff       time.Duration
	MaxResponseBytes int64
	Headers          http.Header
	Transport        http.RoundTripper
	Jar              http.CookieJar
	CheckRedirect    func(req *http.Request, via []*http.Request) error
	MaxRedirects     int // 0=默认 10；<0 禁止跟随；自定义 CheckRedirect 时忽略
	RetryAllMethods  bool
	Breaker          *circuitbreaker.Breaker
	Bulkhead         *bulkhead.Limiter
	// BlockPrivateNetworks 禁止默认 Transport 解析到回环/私网/链路本地/CGNAT 地址，
	// 用于用户可控 URL 的 SSRF 防护。自定义 Transport 时需自行实现同等策略。
	BlockPrivateNetworks bool
	// AllowedHosts 非空时只允许这些目标 host；支持 example.com 与 *.example.com。
	AllowedHosts []string
	// TLSConfig 为空时使用 TLS 1.2+；设置后仍强制最低 TLS 1.2。
	TLSConfig *tls.Config
	// MaxIdleConnsPerHost 默认 20；IdleConnTimeout 默认 90s。
	MaxIdleConnsPerHost int
	IdleConnTimeout     time.Duration
	// Metrics/Name 用于下游调用指标；Name 为空时使用 baseURL host。
	Metrics *metrics.Metrics
	Name    string
	// MaxRequestBytes 限制请求体大小，默认 8 MiB；<=0 使用默认。
	MaxRequestBytes int64
	// Jitter 为退避抖动比例，0 使用默认 20%，<0 关闭。
	Jitter float64
	// OnBlocked 接收 SSRF/白名单拒绝回调，可用于安全事件。
	OnBlocked func(host, reason string)
}

// Request 描述一次 HTTP 调用。Path 相对于 BaseURL，Body 会编码为 JSON；
// RawBody 用于表单、XML、文本或 multipart 等原始字节，不能与 Body 同时设置。
type Request struct {
	Method  string
	Path    string
	Query   url.Values
	Header  http.Header
	Body    any
	RawBody []byte
}

// RawResponse 是未经 JSON 解码的 2xx 响应，包含状态码、Header 和 Body。
type RawResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

type rawResult struct {
	target   *[]byte
	response *RawResponse
}

// HTTPError 表示下游返回非 2xx 状态。
type HTTPError struct {
	Method     string
	URL        string
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (e *HTTPError) Error() string {
	body := strings.TrimSpace(string(e.Body))
	if len(body) > 1024 {
		body = body[:1024] + "..."
	}
	if body == "" {
		return fmt.Sprintf("http client: %s %s returned %d", e.Method, e.URL, e.StatusCode)
	}
	return fmt.Sprintf("http client: %s %s returned %d: %s", e.Method, e.URL, e.StatusCode, body)
}

// Client 是可并发使用的下游 HTTP 客户端。
type Client struct {
	baseURL          string
	httpClient       *http.Client
	headers          http.Header
	maxAttempts      int
	initialBackoff   time.Duration
	maxBackoff       time.Duration
	maxResponseBytes int64
	maxRequestBytes  int64
	retryAllMethods  bool
	jitter           float64
	name             string
	metrics          *metrics.Metrics
	breaker          *circuitbreaker.Breaker
	bulkhead         *bulkhead.Limiter
}

// New 创建客户端。baseURL 必须是带 http/https scheme 和 host 的地址。
func New(baseURL string, opts Options) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("http client: invalid base URL %q", baseURL)
	}
	if opts.Timeout < 0 || opts.MaxAttempts < 0 || opts.InitialBackoff < 0 || opts.MaxBackoff < 0 || opts.MaxResponseBytes < 0 || opts.MaxRequestBytes < 0 {
		return nil, errors.New("http client: options must not be negative")
	}
	if opts.Timeout == 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 3
	}
	if opts.InitialBackoff == 0 {
		opts.InitialBackoff = 100 * time.Millisecond
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = time.Second
	}
	if opts.MaxBackoff < opts.InitialBackoff {
		opts.MaxBackoff = opts.InitialBackoff
	}
	if opts.CheckRedirect == nil {
		opts.CheckRedirect = redirectPolicy(opts.MaxRedirects)
	}
	if opts.BlockPrivateNetworks || len(opts.AllowedHosts) > 0 {
		if err := (OutboundPolicy{BlockPrivateNetworks: opts.BlockPrivateNetworks, AllowedHosts: opts.AllowedHosts}).Validate(); err != nil {
			return nil, err
		}
	}
	if opts.MaxResponseBytes == 0 {
		opts.MaxResponseBytes = 8 << 20
	}
	if opts.MaxRequestBytes == 0 {
		opts.MaxRequestBytes = 8 << 20
	}
	transport := opts.Transport
	if transport == nil {
		base := buildHTTPTransport(opts)
		if opts.BlockPrivateNetworks || len(opts.AllowedHosts) > 0 {
			base.Proxy = nil
			base.DialContext = ssrfDialContext(&net.Dialer{Timeout: opts.Timeout}, OutboundPolicy{
				BlockPrivateNetworks: opts.BlockPrivateNetworks, AllowedHosts: opts.AllowedHosts, OnBlocked: opts.OnBlocked,
			})
		}
		transport = base
	}
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: opts.Timeout, Transport: otelhttp.NewTransport(transport),
			Jar: opts.Jar, CheckRedirect: opts.CheckRedirect,
		},
		headers:          opts.Headers.Clone(),
		maxAttempts:      opts.MaxAttempts,
		initialBackoff:   opts.InitialBackoff,
		maxBackoff:       opts.MaxBackoff,
		maxResponseBytes: opts.MaxResponseBytes,
		maxRequestBytes:  opts.MaxRequestBytes,
		retryAllMethods:  opts.RetryAllMethods,
		jitter:           opts.Jitter,
		name:             defaultClientName(opts.Name, parsed),
		metrics:          opts.Metrics,
		breaker:          opts.Breaker,
		bulkhead:         opts.Bulkhead,
	}, nil
}

// redirectPolicy 默认只允许同源重定向，避免 Authorization/Cookie 被带到其他主机。
// MaxRedirects<0 表示不跟随，返回 3xx 响应；0 使用默认 10 次。
func redirectPolicy(maxRedirects int) func(*http.Request, []*http.Request) error {
	if maxRedirects < 0 {
		return func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	if maxRedirects == 0 {
		maxRedirects = 10
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("http client: stopped after %d redirects", maxRedirects)
		}
		if len(via) == 0 {
			return nil
		}
		origin := via[0].URL
		if !strings.EqualFold(req.URL.Scheme, origin.Scheme) || !strings.EqualFold(req.URL.Host, origin.Host) {
			return fmt.Errorf("http client: cross-origin redirect from %s to %s is not allowed",
				origin.Host, req.URL.Host)
		}
		return nil
	}
}

// SafeTransport 返回拒绝私网/回环/链路本地/CGNAT 目标的默认 Transport，
// 并禁用环境代理。timeout<=0 使用 10s 拨号超时。
func SafeTransport(timeout time.Duration) *http.Transport {
	return SafeTransportWithPolicy(timeout, OutboundPolicy{BlockPrivateNetworks: true})
}

// SafeTransportWithPolicy 按策略限制目标 host 和/或私网地址，并禁用环境代理。
func SafeTransportWithPolicy(timeout time.Duration, policy OutboundPolicy) *http.Transport {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	transport := buildHTTPTransport(Options{Timeout: timeout})
	transport.Proxy = nil
	transport.DialContext = ssrfDialContext(&net.Dialer{Timeout: timeout}, policy)
	return transport
}

// buildHTTPTransport 构造带连接池/TLS 默认加固的 Transport。
func buildHTTPTransport(opts Options) *http.Transport {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	transport := base.Clone()
	transport.MaxIdleConns = 100
	transport.MaxIdleConnsPerHost = opts.MaxIdleConnsPerHost
	if transport.MaxIdleConnsPerHost <= 0 {
		transport.MaxIdleConnsPerHost = 20
	}
	transport.IdleConnTimeout = opts.IdleConnTimeout
	if transport.IdleConnTimeout <= 0 {
		transport.IdleConnTimeout = 90 * time.Second
	}
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.ForceAttemptHTTP2 = true
	tlsConfig := opts.TLSConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{}
	} else {
		tlsConfig = tlsConfig.Clone()
	}
	if tlsConfig.MinVersion < tls.VersionTLS12 {
		tlsConfig.MinVersion = tls.VersionTLS12
	}
	transport.TLSClientConfig = tlsConfig
	return transport
}

// Get 发起 GET JSON 请求。
func (c *Client) Get(ctx context.Context, path string, result any) error {
	return c.Do(ctx, Request{Method: http.MethodGet, Path: path}, result)
}

// Post 发起 POST JSON 请求。
func (c *Client) Post(ctx context.Context, path string, body, result any) error {
	return c.Do(ctx, Request{Method: http.MethodPost, Path: path, Body: body}, result)
}

// Put 发起 PUT JSON 请求。
func (c *Client) Put(ctx context.Context, path string, body, result any) error {
	return c.Do(ctx, Request{Method: http.MethodPut, Path: path, Body: body}, result)
}

// Patch 发起 PATCH JSON 请求。
func (c *Client) Patch(ctx context.Context, path string, body, result any) error {
	return c.Do(ctx, Request{Method: http.MethodPatch, Path: path, Body: body}, result)
}

// Delete 发起 DELETE JSON 请求。
func (c *Client) Delete(ctx context.Context, path string, result any) error {
	return c.Do(ctx, Request{Method: http.MethodDelete, Path: path}, result)
}

// PostForm 以 application/x-www-form-urlencoded 发起 POST，响应按 JSON 解码。
func (c *Client) PostForm(ctx context.Context, path string, form url.Values, result any) error {
	header := make(http.Header)
	header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.Do(ctx, Request{
		Method: http.MethodPost, Path: path, Header: header, RawBody: []byte(form.Encode()),
	}, result)
}

// DoRaw 执行请求并返回 2xx 原始响应字节，保留与 Do 相同的重试和错误语义。
func (c *Client) DoRaw(ctx context.Context, request Request) ([]byte, error) {
	var data []byte
	err := c.Do(ctx, request, rawResult{target: &data})
	return data, err
}

// DoRawResponse 执行请求并返回 2xx 状态码、Header 和原始 Body。
func (c *Client) DoRawResponse(ctx context.Context, request Request) (RawResponse, error) {
	var response RawResponse
	err := c.Do(ctx, request, rawResult{response: &response})
	return response, err
}

// Do 执行请求并将 2xx JSON 响应解码到 result；result=nil 时丢弃响应体。
// 配置 Breaker 后，网络错误、429 和 5xx 计入熔断失败，其他 4xx 不视为下游故障。
func (c *Client) Do(ctx context.Context, request Request, result any) error {
	if c.bulkhead == nil {
		return c.doWithBreaker(ctx, request, result)
	}
	release, err := c.bulkhead.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("http client: bulkhead: %w", err)
	}
	defer release()
	return c.doWithBreaker(ctx, request, result)
}

func (c *Client) doWithBreaker(ctx context.Context, request Request, result any) error {
	if c.breaker == nil {
		return c.do(ctx, request, result)
	}
	permit, err := c.breaker.Acquire()
	if err != nil {
		return fmt.Errorf("http client: circuit breaker: %w", err)
	}
	if ctx.Err() != nil {
		permit.Discard()
		return ctx.Err()
	}
	err = c.do(ctx, request, result)
	if ctx.Err() != nil {
		permit.Discard()
		return err
	}
	failed := err != nil
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		failed = httpErr.StatusCode == http.StatusTooManyRequests || httpErr.StatusCode >= 500
	}
	permit.Record(!failed)
	return err
}

func (c *Client) do(ctx context.Context, request Request, result any) error {
	method := request.Method
	if method == "" {
		method = http.MethodGet
	}
	var body []byte
	var err error
	if request.Body != nil && request.RawBody != nil {
		return errors.New("http client: Body and RawBody are mutually exclusive")
	}
	if request.RawBody != nil {
		body = append([]byte(nil), request.RawBody...)
	} else if request.Body != nil {
		body, err = json.Marshal(request.Body)
		if err != nil {
			return fmt.Errorf("http client: encode request: %w", err)
		}
	}
	if int64(len(body)) > c.maxRequestBytes {
		return fmt.Errorf("http client: request body exceeds %d bytes", c.maxRequestBytes)
	}
	if c.metrics != nil {
		c.metrics.RecordHTTPClientRequestBytes(c.name, len(body))
	}
	endpoint := c.baseURL + "/" + strings.TrimPrefix(request.Path, "/")
	if len(request.Query) > 0 {
		endpoint += "?" + request.Query.Encode()
	}
	headers := c.headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	for key, values := range request.Header {
		headers[key] = append([]string(nil), values...)
	}
	if request.Body != nil && headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "application/json")
	}
	if headers.Get("Accept") == "" {
		if request.RawBody != nil {
			headers.Set("Accept", "*/*")
		} else {
			headers.Set("Accept", "application/json")
		}
	}
	if headers.Get("X-Request-ID") == "" {
		if requestID := httpx.RequestIDFrom(ctx); requestID != "" {
			headers.Set("X-Request-ID", requestID)
		}
	}
	retryable := c.retryAllMethods || idempotentMethod(method) || headers.Get("Idempotency-Key") != ""

	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		attemptStarted := time.Now()
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("http client: create request: %w", err)
		}
		req.Header = headers.Clone()
		if c.metrics != nil {
			var phaseMu sync.Mutex
			var dnsStart, connectStart, tlsStart time.Time
			elapsed := func(start time.Time) time.Duration {
				if start.IsZero() {
					return 0
				}
				return time.Since(start)
			}
			trace := &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) {
					state := "new"
					if info.Reused {
						state = "reused"
					}
					c.metrics.RecordHTTPClientConnection(c.name, state)
				},
				DNSStart: func(httptrace.DNSStartInfo) {
					phaseMu.Lock()
					dnsStart = time.Now()
					phaseMu.Unlock()
				},
				DNSDone: func(httptrace.DNSDoneInfo) {
					phaseMu.Lock()
					start := dnsStart
					dnsStart = time.Time{}
					phaseMu.Unlock()
					if d := elapsed(start); d > 0 {
						c.metrics.RecordHTTPClientPhase(c.name, "dns", d)
					}
				},
				ConnectStart: func(string, string) {
					phaseMu.Lock()
					connectStart = time.Now()
					phaseMu.Unlock()
				},
				ConnectDone: func(string, string, error) {
					phaseMu.Lock()
					start := connectStart
					connectStart = time.Time{}
					phaseMu.Unlock()
					if d := elapsed(start); d > 0 {
						c.metrics.RecordHTTPClientPhase(c.name, "connect", d)
					}
				},
				TLSHandshakeStart: func() {
					phaseMu.Lock()
					tlsStart = time.Now()
					phaseMu.Unlock()
				},
				TLSHandshakeDone: func(tls.ConnectionState, error) {
					phaseMu.Lock()
					start := tlsStart
					tlsStart = time.Time{}
					phaseMu.Unlock()
					if d := elapsed(start); d > 0 {
						c.metrics.RecordHTTPClientPhase(c.name, "tls", d)
					}
				},
			}
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
		}
		response, err := c.httpClient.Do(req)
		if err != nil {
			c.record(method, "error", attemptStarted)
			if ctx.Err() != nil {
				return fmt.Errorf("http client: %s %s: %w", method, endpoint, ctx.Err())
			}
			if !retryable || attempt == c.maxAttempts {
				return fmt.Errorf("http client: %s %s: %w", method, endpoint, err)
			}
			if err := waitBackoff(ctx, c.withJitter(backoff(c.initialBackoff, c.maxBackoff, attempt))); err != nil {
				return err
			}
			continue
		}
		c.record(method, strconv.Itoa(response.StatusCode), attemptStarted)
		data, readErr := readAndClose(response, c.maxResponseBytes)
		if readErr != nil {
			return readErr
		}
		if c.metrics != nil {
			c.metrics.RecordHTTPClientResponseBytes(c.name, len(data))
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			httpErr := &HTTPError{Method: method, URL: endpoint, StatusCode: response.StatusCode, Header: response.Header.Clone(), Body: data}
			if retryable && attempt < c.maxAttempts && retryableStatus(response.StatusCode) {
				delay := retryAfter(response.Header.Get("Retry-After"))
				if delay <= 0 {
					delay = c.withJitter(backoff(c.initialBackoff, c.maxBackoff, attempt))
				}
				if err := waitBackoff(ctx, delay); err != nil {
					return err
				}
				continue
			}
			return httpErr
		}
		if raw, ok := result.(rawResult); ok {
			if raw.target != nil {
				*raw.target = data
			}
			if raw.response != nil {
				raw.response.StatusCode = response.StatusCode
				raw.response.Header = response.Header.Clone()
				raw.response.Body = data
			}
			return nil
		}
		if result != nil && len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, result); err != nil {
				return fmt.Errorf("http client: decode %s response: %w", response.Status, err)
			}
		}
		return nil
	}
	return nil
}

func (c *Client) withJitter(delay time.Duration) time.Duration {
	jitter := c.jitter
	if jitter < 0 {
		return delay
	}
	if jitter == 0 {
		jitter = 0.2
	}
	if jitter > 1 {
		jitter = 1
	}
	factor := 1 + jitter*(2*rand.Float64()-1)
	return time.Duration(float64(delay) * factor)
}

func (c *Client) record(method, status string, started time.Time) {
	if c.metrics != nil {
		c.metrics.RecordHTTPClient(c.name, method, status, time.Since(started))
	}
}

func defaultClientName(name string, parsed *url.URL) string {
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return parsed.Host
}

func idempotentMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func readAndClose(response *http.Response, maximum int64) ([]byte, error) {
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil {
		return nil, fmt.Errorf("http client: read response: %w", err)
	}
	if int64(len(data)) > maximum {
		return nil, fmt.Errorf("http client: response exceeds %d bytes", maximum)
	}
	return data, nil
}

func retryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return time.Until(at)
	}
	return 0
}

func backoff(initial, maximum time.Duration, attempt int) time.Duration {
	delay := initial
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			return maximum
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
}

func waitBackoff(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
