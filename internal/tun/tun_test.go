//go:build linux

package tun

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/fdbased"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// device is the other end of the TUN: a second netstack with an address, as
// the apps on a phone would see the VPN interface.
func device(t *testing.T, fd int) *stack.Stack {
	t.Helper()
	ep, err := fdbased.New(&fdbased.Options{FDs: []int{fd}, MTU: 1500})
	if err != nil {
		t.Fatal(err)
	}
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	if e := s.CreateNIC(1, ep); e != nil {
		t.Fatal(e)
	}
	for _, a := range []tcpip.ProtocolAddress{
		{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4([4]byte{10, 0, 0, 2}).WithPrefix()},
		{Protocol: ipv6.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom16([16]byte{0xfd, 0, 15: 2}).WithPrefix()},
	} {
		if e := s.AddProtocolAddress(1, a, stack.AddressProperties{}); e != nil {
			t.Fatal(e)
		}
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}, {Destination: header.IPv6EmptySubnet, NIC: 1}})
	t.Cleanup(s.Close)
	return s
}

func pair(t *testing.T) (int, int) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	return fds[0], fds[1]
}

func echoServer(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func TestTCPFlowsBecomeStreamsAndDNSIsAnswered(t *testing.T) {
	fa, fb := pair(t)
	echo := echoServer(t)
	var mu sync.Mutex
	var dialed []string
	tunStack, err := New(Config{
		FD: fa,
		DialTCP: func(ctx context.Context, addr string) (net.Conn, error) {
			mu.Lock()
			dialed = append(dialed, addr)
			mu.Unlock()
			if addr == "198.51.100.9:81" {
				return nil, io.ErrUnexpectedEOF // the exit could not reach it
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo) // stands in for the tunnel stream
		},
		DNS: func(ctx context.Context, q []byte) ([]byte, error) {
			return append([]byte("answer:"), q...), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tunStack.Close()
	dev := device(t, fb)

	// 1. a TCP connection to any address arrives as one stream to that address
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 51, 100, 7}), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("dial through the stack: %v", err)
	}
	want := bytes.Repeat([]byte("hstun-tun "), 50000) // 500 KB each way
	go func() { _, _ = c.Write(want) }()
	got := make([]byte, len(want))
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("echo through the stack: %v", err)
	}
	c.Close()
	mu.Lock()
	first := append([]string(nil), dialed...)
	mu.Unlock()
	if len(first) != 1 || first[0] != "198.51.100.7:443" {
		t.Fatalf("dialed %v, want the app's destination", first)
	}

	// 2. a target the exit cannot reach is a refused connection for the app
	start := time.Now()
	if _, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 51, 100, 9}), Port: 81}, ipv4.ProtocolNumber); err == nil {
		t.Fatal("a failed stream was accepted")
	}
	if time.Since(start) > 3*time.Second || tunStack.Stats.TCPFailed.Load() != 1 {
		t.Fatal("a failed stream was not refused at once")
	}

	// 3. IPv6 is refused at once
	if _, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 15: 1}), Port: 443}, ipv6.ProtocolNumber); err == nil {
		t.Fatal("an IPv6 connection was accepted")
	}
	if tunStack.Stats.TCPRefusedV6.Load() != 1 {
		t.Fatal("IPv6 refusal not counted")
	}

	// 4. DNS on port 53 is answered by the DNS function
	u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{1, 1, 1, 1}), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	q := []byte("0123456789ab-query")
	if _, err := u.Write(q); err != nil {
		t.Fatal(err)
	}
	_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 512)
	n, err := u.Read(buf)
	if err != nil || string(buf[:n]) != "answer:"+string(q) {
		t.Fatalf("dns answer %q, %v", buf[:n], err)
	}
}

func TestDNSOverTCPFraming(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var h [2]byte
		_, _ = io.ReadFull(c, h[:])
		q := make([]byte, int(h[0])<<8|int(h[1]))
		_, _ = io.ReadFull(c, q)
		ans := append([]byte("A:"), q...)
		_, _ = c.Write(append([]byte{byte(len(ans) >> 8), byte(len(ans))}, ans...))
	}()
	f := DNSOverTCP(func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", l.Addr().String())
	}, "1.1.1.1:53")
	ans, err := f(context.Background(), []byte("0123456789abQ"))
	if err != nil || string(ans) != "A:0123456789abQ" {
		t.Fatalf("got %q, %v", ans, err)
	}
	if _, err := f(context.Background(), []byte("short")); err == nil {
		t.Fatal("a too short query was sent")
	}
}
