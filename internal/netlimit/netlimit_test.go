package netlimit

import (
	"net"
	"testing"
	"time"
)

func TestLimitListener(t *testing.T) {
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := Limit(base, 1)
	defer lis.Close()
	accepted := make(chan net.Conn, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	first, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	var firstServer net.Conn
	select {
	case firstServer = <-accepted:
	case <-time.After(time.Second):
		t.Fatal("first connection not accepted")
	}
	second, err := net.Dial("tcp", lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	select {
	case <-accepted:
		t.Fatal("second connection accepted before slot was released")
	case <-time.After(100 * time.Millisecond):
	}
	if err := firstServer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case secondServer := <-accepted:
		_ = secondServer.Close()
	case <-time.After(time.Second):
		t.Fatal("second connection not accepted after slot release")
	}
}

func TestLimitZeroReturnsOriginal(t *testing.T) {
	base, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if Limit(base, 0) != base {
		t.Fatal("max<=0 should return original listener")
	}
}
