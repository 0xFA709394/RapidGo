// Package netlimit 提供带连接数上限的 net.Listener。
package netlimit

import (
	"net"
	"sync"
)

// Listener 限制同时打开的连接数；超过上限时 Accept 阻塞，由操作系统 backlog 排队。
type Listener struct {
	net.Listener
	sem    chan struct{}
	closed chan struct{}
	once   sync.Once
}

// Limit 包装监听器；max<=0 时原样返回。
func Limit(lis net.Listener, max int) net.Listener {
	if lis == nil || max <= 0 {
		return lis
	}
	return &Listener{Listener: lis, sem: make(chan struct{}, max), closed: make(chan struct{})}
}

// Accept 获取连接槽位后接受连接。
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitConn{Conn: conn, release: func() { <-l.sem }}, nil
}

// Close 关闭底层监听器并唤醒阻塞的 Accept。
func (l *Listener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

type limitConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
