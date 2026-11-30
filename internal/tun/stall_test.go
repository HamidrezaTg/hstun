//go:build linux

package tun

import (
	"context"
	"net"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"

	"hstun/internal/dgram"
	"hstun/internal/proto"
)

// slowUDPConfig is a stack config whose OpenUDP takes 4 s and then fails (the
// tunnel's yamux SYN backlog full, a slow carrier, an exit that stopped answering).
func slowUDPConfig(echo string) Config {
	return Config{
		DialTCP: func(ctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", echo)
		},
		UDPLevel: func() int { return proto.UDPAll },
		OpenUDP: func(ctx context.Context, first proto.UDPDest, flags byte) (*dgram.Assoc, error) {
			select {
			case <-time.After(4 * time.Second):
			case <-ctx.Done():
			}
			return nil, context.DeadlineExceeded
		},
	}
}

// tcpAfterUDPBurst sends one datagram on each of 64 new UDP flows, then times a TCP connect.
func tcpAfterUDPBurst(t *testing.T, dev *stack.Stack) time.Duration {
	t.Helper()
	for i := 0; i < 64; i++ {
		u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{9, 9, 9, byte(i)}), Port: uint16(9000 + i)}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = u.Write([]byte("x"))
		defer u.Close()
	}
	time.Sleep(100 * time.Millisecond)
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{8, 8, 4, 4}), Port: 80}, ipv4.ProtocolNumber)
	el := time.Since(t0)
	if err != nil {
		t.Fatalf("TCP connect: %v", err)
	}
	c.Close()
	return el
}

// Audit F3-04: a slow UDP open must not block gVisor's packet processor, or
// every flow (TCP included) waits behind it.
func TestSlowUDPOpenDoesNotStallTheStack(t *testing.T) {
	a, b := pair(t)
	cfg := slowUDPConfig(echoServer(t))
	cfg.FD = a
	st, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if el := tcpAfterUDPBurst(t, device(t, b)); el > 2*time.Second {
		t.Fatalf("TCP handshake stalled %v behind pending UDP opens", el)
	}
}

// The same on the Device path (Windows: one goroutine reads the Wintun adapter and runs the stack's handlers).
func TestSlowUDPOpenDoesNotStallTheDeviceStack(t *testing.T) {
	a, b := pair(t)
	st, err := NewWithDevice(&fdDevice{fd: a}, slowUDPConfig(echoServer(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if el := tcpAfterUDPBurst(t, device(t, b)); el > 2*time.Second {
		t.Fatalf("TCP handshake stalled %v behind pending UDP opens", el)
	}
}

// Above maxPendingUDP flows waiting for their association, new flows are refused at once.
func TestPendingUDPOpensAreBounded(t *testing.T) {
	a, b := pair(t)
	cfg := slowUDPConfig(echoServer(t))
	cfg.FD = a
	st, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev := device(t, b)
	for i := 0; i < maxPendingUDP+20; i++ {
		u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{9, 9, byte(i >> 8), byte(i)}), Port: 7000}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = u.Write([]byte("x"))
		defer u.Close()
	}
	deadline := time.Now().Add(3 * time.Second)
	for st.Stats.UDPDropped.Load() < 20 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if d := st.Stats.UDPDropped.Load(); d < 20 {
		t.Fatalf("dropped %d new flows while %d opens were pending, want >= 20", d, maxPendingUDP)
	}
}
