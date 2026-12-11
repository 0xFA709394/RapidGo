package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"
)

// blockedIP 判断地址是否属于不应由用户可控 URL 访问的内网/本机/链路本地范围。
func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	// CGNAT 100.64.0.0/10 也常被云环境用于内部地址。
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return true
	}
	return false
}

// ssrfDialContext 只允许连接公网地址，避免下游 URL 指向 localhost、云元数据或内网。
func ssrfDialContext(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("http client: invalid address %q: %w", address, err)
		}
		var ips []net.IP
		if parsed := net.ParseIP(host); parsed != nil {
			ips = []net.IP{parsed}
		} else {
			resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("http client: resolve %s: %w", host, err)
			}
			for _, item := range resolved {
				ips = append(ips, item.IP)
			}
		}
		for _, ip := range ips {
			if blockedIP(ip) {
				continue
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		return nil, errors.New("http client: destination resolves to a blocked private/internal address")
	}
}
