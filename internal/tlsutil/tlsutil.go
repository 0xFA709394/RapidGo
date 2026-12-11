// Package tlsutil 提供支持证书文件热更新的 TLS 配置。
package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sync"
	"time"
)

// Reloader 在每次 TLS 握手时检查证书/私钥文件 mtime，变化后原子加载新证书。
type Reloader struct {
	certFile   string
	keyFile    string
	minVersion uint16

	mu      sync.Mutex
	cert    tls.Certificate
	certMod time.Time
	keyMod  time.Time

	onReload func(time.Time)
}

// New 加载初始证书并返回 Reloader；证书非法时立即失败。
func New(certFile, keyFile string, minVersion uint16) (*Reloader, error) {
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("tlsutil: cert and key files required")
	}
	if minVersion == 0 {
		minVersion = tls.VersionTLS12
	}
	r := &Reloader{certFile: certFile, keyFile: keyFile, minVersion: minVersion}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// SetReloadObserver 在初始加载和热更新后回调证书过期时间。
func (r *Reloader) SetReloadObserver(fn func(time.Time)) {
	r.mu.Lock()
	r.onReload = fn
	cert := r.cert
	r.mu.Unlock()
	if fn != nil {
		r.notify(cert, fn)
	}
}

// TLSConfig 返回使用动态证书的配置。
func (r *Reloader) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     r.minVersion,
		GetCertificate: r.GetCertificate,
	}
}

// GetCertificate 返回当前证书；文件 mtime 变化时尝试重新加载，失败则继续使用旧证书。
func (r *Reloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	certMod, keyMod, err := r.modTimes()
	if err != nil {
		r.mu.Lock()
		cert := r.cert
		r.mu.Unlock()
		return &cert, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if certMod.After(r.certMod) || keyMod.After(r.keyMod) {
		cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
		if err != nil {
			cert := r.cert
			return &cert, nil
		}
		r.cert = cert
		r.certMod = certMod
		r.keyMod = keyMod
		if r.onReload != nil {
			r.notify(cert, r.onReload)
		}
	}
	cert := r.cert
	return &cert, nil
}

// reload 同步加载初始证书。
func (r *Reloader) reload() error {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("tlsutil: load certificate: %w", err)
	}
	certMod, keyMod, err := r.modTimes()
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.cert = cert
	r.certMod = certMod
	r.keyMod = keyMod
	observer := r.onReload
	r.mu.Unlock()
	if observer != nil {
		r.notify(cert, observer)
	}
	return nil
}

func (r *Reloader) notify(cert tls.Certificate, fn func(time.Time)) {
	if len(cert.Certificate) == 0 {
		return
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return
	}
	fn(leaf.NotAfter)
}

func (r *Reloader) modTimes() (time.Time, time.Time, error) {
	certInfo, err := os.Stat(r.certFile)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	keyInfo, err := os.Stat(r.keyFile)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return certInfo.ModTime(), keyInfo.ModTime(), nil
}
