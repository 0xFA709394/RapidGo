package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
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

// OutboundPolicy 控制下游拨号的安全策略。
type OutboundPolicy struct {
	BlockPrivateNetworks bool
	// AllowedHosts 为允许的目标 host；支持 example.com 精确匹配和 *.example.com 后缀匹配。
	AllowedHosts []string
	// OnBlocked 在目标被策略拒绝时回调，可用于安全事件/审计；应快速返回。
	OnBlocked func(host, reason string)
}

// AllowsHost 判断 host 是否满足白名单；空白名单允许任意 host。
// Validate 检查 AllowedHosts 配置是否合法。
func (p OutboundPolicy) Validate() error {
	for _, raw := range p.AllowedHosts {
		host := strings.TrimSpace(raw)
		if host == "" {
			return errors.New("http client: allowed host must not be empty")
		}
		if strings.Contains(host, "://") || strings.ContainsAny(host, "/ \t\r\n") {
			return fmt.Errorf("http client: invalid allowed host %q", raw)
		}
		if strings.HasPrefix(host, "*.") {
			body := host[2:]
			if body == "" || strings.Contains(body, "*") {
				return fmt.Errorf("http client: invalid wildcard host %q", raw)
			}
			continue
		}
		if strings.Contains(host, "*") {
			return fmt.Errorf("http client: wildcard must be a *. prefix: %q", raw)
		}
	}
	return nil
}

func (p OutboundPolicy) AllowsHost(host string) bool { return p.allowsHost(host) }

func (p OutboundPolicy) allowsHost(host string) bool {
	if len(p.AllowedHosts) == 0 {
		return true
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	for _, allowed := range p.AllowedHosts {
		allowed = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(allowed)), ".")
		if allowed == "" {
			continue
		}
		if strings.HasPrefix(allowed, "*.") {
			suffix := strings.TrimPrefix(allowed, "*")
			if host == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(host, suffix) {
				return true
			}
			continue
		}
		if host == allowed {
			return true
		}
	}
	return false
}

// ssrfDialContext 只允许连接公网地址，避免下游 URL 指向 localhost、云元数据或内网。
func ssrfDialContext(dialer *net.Dialer, policy OutboundPolicy) func(context.Context, string, string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("http client: invalid address %q: %w", address, err)
		}
		if !policy.allowsHost(host) {
			if policy.OnBlocked != nil {
				policy.OnBlocked(host, "host_not_allowlisted")
			}
			return nil, fmt.Errorf("http client: destination host %q is not allowlisted", host)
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
			if policy.BlockPrivateNetworks && blockedIP(ip) {
				continue
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		if policy.BlockPrivateNetworks {
			if policy.OnBlocked != nil {
				policy.OnBlocked(host, "private_address")
			}
			return nil, errors.New("http client: destination resolves to a blocked private/internal address")
		}
		return nil, errors.New("http client: destination has no usable address")
	}
}
