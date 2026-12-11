package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// PoolReloader 按文件 mtime 重新加载客户端 CA 证书池。
type PoolReloader struct {
	path string

	mu       sync.Mutex
	pool     *x509.CertPool
	modTime  int64
	size     int64
	notAfter time.Time
	onReload func(time.Time)
}

// NewPool 创建客户端 CA 池并立即加载。
func NewPool(path string) (*PoolReloader, error) {
	if path == "" {
		return nil, errors.New("tlsutil: client CA path required")
	}
	r := &PoolReloader{path: path}
	if _, err := r.Pool(); err != nil {
		return nil, err
	}
	return r, nil
}

// Pool 返回当前 CA 池；文件变化时重新加载，加载失败保留旧池并返回错误。
func (r *PoolReloader) Pool() (*x509.CertPool, error) {
	info, err := os.Stat(r.path)
	if err != nil {
		return r.current(), fmt.Errorf("tlsutil: stat client CA: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pool != nil && info.ModTime().UnixNano() == r.modTime && info.Size() == r.size {
		return r.pool, nil
	}
	data, err := os.ReadFile(r.path)
	if err != nil {
		return r.pool, fmt.Errorf("tlsutil: read client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return r.pool, fmt.Errorf("tlsutil: client CA %s contains no certificate", r.path)
	}
	r.pool = pool
	r.modTime = info.ModTime().UnixNano()
	r.size = info.Size()
	r.notAfter = earliestNotAfter(data)
	observer := r.onReload
	notAfter := r.notAfter
	go func() {
		if observer != nil && !notAfter.IsZero() {
			observer(notAfter)
		}
	}()
	return pool, nil
}

// NotAfter 返回客户端 CA 中最早的证书过期时间。
func (r *PoolReloader) NotAfter() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.notAfter
}

// SetReloadObserver 在首次加载和 CA 热更新后回调最早过期时间。
func (r *PoolReloader) SetReloadObserver(fn func(time.Time)) {
	r.mu.Lock()
	r.onReload = fn
	notAfter := r.notAfter
	r.mu.Unlock()
	if fn != nil && !notAfter.IsZero() {
		fn(notAfter)
	}
}

func earliestNotAfter(data []byte) time.Time {
	var earliest time.Time
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			break
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		if earliest.IsZero() || cert.NotAfter.Before(earliest) {
			earliest = cert.NotAfter
		}
	}
	return earliest
}

func (r *PoolReloader) current() *x509.CertPool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pool
}

// ApplyClientCA 配置客户端证书校验，并通过 GetConfigForClient 热加载 CA 文件。
func ApplyClientCA(cfg *tls.Config, path string, required bool) (*PoolReloader, error) {
	reloader, err := NewPool(path)
	if err != nil {
		return nil, err
	}
	cfg.ClientCAs = reloader.current()
	cfg.ClientAuth = tls.VerifyClientCertIfGiven
	if required {
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	base := cfg.Clone()
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		pool, err := reloader.Pool()
		if err != nil {
			return nil, err
		}
		clone := base.Clone()
		clone.ClientCAs = pool
		return clone, nil
	}
	return reloader, nil
}
