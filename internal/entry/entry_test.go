package entry

import (
	"net"
	"testing"

	"hstun/internal/netx"
)

type remoteConn struct {
	net.Conn
	addr net.Addr
}

func (c remoteConn) RemoteAddr() net.Addr { return c.addr }

// forward_max_conns_per_ip is enforced: a source past its cap is refused, a slot comes back when a connection ends, and a source on this
// machine is never capped.
func TestPerSourceCapIsEnforced(t *testing.T) {
	e := &Entry{perIP: netx.NewIPLimiter(2)}
	remote := func(ip string) net.Conn {
		return remoteConn{addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}}
	}
	r1, ok1 := e.acquire(remote("203.0.113.7"))
	_, ok2 := e.acquire(remote("203.0.113.7"))
	_, ok3 := e.acquire(remote("203.0.113.7"))
	if !ok1 || !ok2 || ok3 {
		t.Fatalf("cap 2: got %v %v %v", ok1, ok2, ok3)
	}
	if _, ok := e.acquire(remote("203.0.113.8")); !ok {
		t.Fatal("another source was refused")
	}
	r1()
	if _, ok := e.acquire(remote("203.0.113.7")); !ok {
		t.Fatal("the slot did not come back")
	}
	for i := 0; i < 10; i++ {
		if _, ok := e.acquire(remote("127.0.0.1")); !ok {
			t.Fatal("a local source was capped")
		}
	}
}
