// Package httptestx 提供基于 httpx 的测试辅助：一行搭建带路由的测试服务、
// 统一响应断言工具，减少业务单测的样板代码。
package httptestx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

// Envelope 统一响应结构（测试断言用）。
type Envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// NewServer 创建挂载了 reg 中路由的测试服务（随测试自动关闭）。
func NewServer(t *testing.T, reg func(r *httpx.Router)) *httptest.Server {
	t.Helper()
	r := httpx.NewRouter()
	reg(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts
}

// Do 执行请求并解码统一响应。
func Do(t *testing.T, method, url string, body any, header map[string]string) (*http.Response, Envelope) {
	t.Helper()
	var req *http.Request
	var err error
	if body != nil {
		data, merr := json.Marshal(body)
		if merr != nil {
			t.Fatalf("marshal body: %v", merr)
		}
		req, err = http.NewRequest(method, url, bytes.NewReader(data))
	} else {
		req, err = http.NewRequest(method, url, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	var env Envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode envelope: %v (status %d)", err, resp.StatusCode)
	}
	return resp, env
}

// GetJSON GET 请求并断言成功，返回 data 字段解码结果。
func GetJSON(t *testing.T, url string, out any) {
	t.Helper()
	resp, env := Do(t, http.MethodGet, url, nil, nil)
	if resp.StatusCode != 200 || env.Code != 0 {
		t.Fatalf("GET %s failed: http=%d code=%d msg=%s", url, resp.StatusCode, env.Code, env.Msg)
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("decode data: %v", err)
		}
	}
}

// PostJSON POST JSON 并断言成功，返回 data 字段解码结果。
func PostJSON(t *testing.T, url string, body, out any) {
	t.Helper()
	resp, env := Do(t, http.MethodPost, url, body, nil)
	if resp.StatusCode != 200 || env.Code != 0 {
		t.Fatalf("POST %s failed: http=%d code=%d msg=%s", url, resp.StatusCode, env.Code, env.Msg)
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			t.Fatalf("decode data: %v", err)
		}
	}
}

// AssertCode 断言响应的业务错误码与 HTTP 状态。
func AssertCode(t *testing.T, resp *http.Response, env Envelope, httpStatus, bizCode int) {
	t.Helper()
	if resp.StatusCode != httpStatus {
		t.Fatalf("http status: got %d want %d (msg=%s)", resp.StatusCode, httpStatus, env.Msg)
	}
	if env.Code != bizCode {
		t.Fatalf("biz code: got %d want %d (msg=%s)", env.Code, bizCode, env.Msg)
	}
}

var _ = fmt.Sprintf
