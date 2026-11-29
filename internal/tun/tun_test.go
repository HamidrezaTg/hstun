//go:build linux

package tun

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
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

	"hstun/internal/dgram"
	"hstun/internal/proto"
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

// fakeUDP stands in for the tunnel's UDP associations: it answers every datagram
// with "u:" + it, from the address it was sent to, and records each open.
type fakeUDP struct {
	mu    sync.Mutex
	opens []string // "flags dest"
	level atomic.Int32
}

func (f *fakeUDP) open(ctx context.Context, first proto.UDPDest, flags byte) (*dgram.Assoc, error) {
	f.mu.Lock()
	f.opens = append(f.opens, fmt.Sprintf("%d %s", flags, first))
	f.mu.Unlock()
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		_ = proto.WriteReply(b, proto.ReplyOK)
		buf := make([]byte, proto.MaxUDPFrame)
		for {
			d, p, err := proto.ReadUDPFrame(b, buf)
			if err != nil {
				return
			}
			fr, _ := proto.AppendUDPFrame(nil, d, append([]byte("u:"), p...))
			if _, err := b.Write(fr); err != nil {
				return
			}
		}
	}()
	return dgram.New(a, dgram.Options{ExpectReply: true}), nil
}

func (f *fakeUDP) openList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opens...)
}

func udpAsk(t *testing.T, dev *stack.Stack, to tcpip.Address, port uint16, proto tcpip.NetworkProtocolNumber, msg string) (string, error) {
	t.Helper()
	u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: to, Port: port}, proto)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err := u.Write([]byte(msg)); err != nil {
		return "", err
	}
	_ = u.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := u.Read(buf)
	return string(buf[:n]), err
}

func TestUDPFlowsBecomeAssociations(t *testing.T) {
	fa, fb := pair(t)
	f := &fakeUDP{}
	var tcpDNS atomic.Int64
	tunStack, err := New(Config{
		FD:      fa,
		DialTCP: func(ctx context.Context, addr string) (net.Conn, error) { return nil, io.EOF },
		DNS: func(ctx context.Context, q []byte) ([]byte, error) {
			tcpDNS.Add(1)
			return append([]byte("tcp:"), q...), nil
		},
		OpenUDP:   f.open,
		UDPLevel:  func() int { return int(f.level.Load()) },
		DNSServer: "9.9.9.9:53",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tunStack.Close()
	dev := device(t, fb)
	v4 := func(a, b, c, d byte) tcpip.Address { return tcpip.AddrFrom4([4]byte{a, b, c, d}) }
	q := "0123456789ab-query"

	// 1. an exit without UDP: DNS over TCP, other UDP refused
	if ans, err := udpAsk(t, dev, v4(1, 1, 1, 1), 53, ipv4.ProtocolNumber, q); err != nil || ans != "tcp:"+q {
		t.Fatalf("dns without exit udp: %q %v", ans, err)
	}
	if _, err := udpAsk(t, dev, v4(198, 51, 100, 7), 5000, ipv4.ProtocolNumber, "x"); err == nil || tunStack.Stats.UDPDropped.Load() != 1 {
		t.Fatalf("udp without exit udp was carried (%v)", err)
	}

	// 2. an exit with udp53: DNS goes as UDP to the resolver, with the dns flag
	f.level.Store(proto.UDPDNS)
	if ans, err := udpAsk(t, dev, v4(1, 1, 1, 1), 53, ipv4.ProtocolNumber, q); err != nil || ans != "u:"+q {
		t.Fatalf("dns as udp: %q %v", ans, err)
	}
	if o := f.openList(); len(o) != 1 || o[0] != "1 9.9.9.9:53" || tcpDNS.Load() != 1 || tunStack.Stats.DNSOverUDP.Load() != 1 {
		t.Fatalf("opens %v, tcp dns %d", o, tcpDNS.Load())
	}
	if _, err := udpAsk(t, dev, v4(198, 51, 100, 7), 5000, ipv4.ProtocolNumber, "x"); err == nil {
		t.Fatal("a non-DNS flow was carried by a udp53 exit")
	}

	// 3. an exit with all UDP: flows become associations to their own destination
	f.level.Store(proto.UDPAll)
	for i := range 3 {
		if ans, err := udpAsk(t, dev, v4(198, 51, 100, 7), 5000, ipv4.ProtocolNumber, fmt.Sprint("hi", i)); err != nil || ans != fmt.Sprint("u:hi", i) {
			t.Fatalf("udp flow: %q %v", ans, err)
		}
	}
	if o := f.openList(); o[len(o)-1] != "0 198.51.100.7:5000" || tunStack.Stats.UDPFlows.Load() < 1 {
		t.Fatalf("opens %v", o)
	}
	// QUIC is refused at once by default, IPv6 too
	n := len(f.openList())
	if _, err := udpAsk(t, dev, v4(198, 51, 100, 7), 443, ipv4.ProtocolNumber, "quic"); err == nil || tunStack.Stats.QUICBlocked.Load() != 1 {
		t.Fatalf("QUIC was carried (%v)", err)
	}
	if _, err := udpAsk(t, dev, tcpip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 15: 1}), 5000, ipv6.ProtocolNumber, "v6"); err == nil {
		t.Fatal("an IPv6 UDP flow was carried")
	}
	if len(f.openList()) != n {
		t.Fatal("a refused flow opened an association")
	}
}

func TestQUICAllowed(t *testing.T) {
	fa, fb := pair(t)
	f := &fakeUDP{}
	f.level.Store(proto.UDPAll)
	tunStack, err := New(Config{
		FD: fa, DialTCP: func(ctx context.Context, addr string) (net.Conn, error) { return nil, io.EOF },
		OpenUDP: f.open, UDPLevel: func() int { return int(f.level.Load()) }, AllowQUIC: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tunStack.Close()
	dev := device(t, fb)
	if ans, err := udpAsk(t, dev, tcpip.AddrFrom4([4]byte{198, 51, 100, 8}), 443, ipv4.ProtocolNumber, "quic"); err != nil || ans != "u:quic" {
		t.Fatalf("QUIC with quic = allow: %q %v", ans, err)
	}
}

// A quiet flow is closed after UDPIdle; the next datagram opens a new association.
func TestUDPFlowIdle(t *testing.T) {
	fa, fb := pair(t)
	f := &fakeUDP{}
	f.level.Store(proto.UDPAll)
	tunStack, err := New(Config{
		FD: fa, DialTCP: func(ctx context.Context, addr string) (net.Conn, error) { return nil, io.EOF },
		OpenUDP: f.open, UDPLevel: func() int { return int(f.level.Load()) }, UDPIdle: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tunStack.Close()
	dev := device(t, fb)
	u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 51, 100, 9}), Port: 7000}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	buf := make([]byte, 100)
	for i := range 2 {
		_, _ = u.Write([]byte("a"))
		_ = u.SetReadDeadline(time.Now().Add(2 * time.Second))
		if n, err := u.Read(buf); err != nil || string(buf[:n]) != "u:a" {
			t.Fatalf("%d: %q %v", i, buf[:n], err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if n := len(f.openList()); n != 2 {
		t.Fatalf("%d associations, want a new one after the idle close", n)
	}
}

// A flow to a call port is realtime (opened with the flag, in the background), and
// so is the next flow from the same app socket to a peer on an ordinary port; a
// flow from another socket is not.
func TestUDPRealtimeFlows(t *testing.T) {
	fa, fb := pair(t)
	f := &fakeUDP{}
	f.level.Store(proto.UDPAll)
	tunStack, err := New(Config{
		FD: fa, DialTCP: func(ctx context.Context, addr string) (net.Conn, error) { return nil, io.EOF },
		OpenUDP: f.open, UDPLevel: func() int { return int(f.level.Load()) },
		IsRealtime: func(d proto.UDPDest) bool { return d.Port == 3478 },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tunStack.Close()
	dev := device(t, fb)
	v4 := func(a, b, c, d byte) tcpip.Address { return tcpip.AddrFrom4([4]byte{a, b, c, d}) }
	ask := func(lport uint16, to tcpip.Address, port uint16, msg string) {
		t.Helper()
		u, err := gonet.DialUDP(dev, &tcpip.FullAddress{NIC: 1, Port: lport}, &tcpip.FullAddress{NIC: 1, Addr: to, Port: port}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		_, _ = u.Write([]byte(msg))
		_ = u.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 2048)
		n, err := u.Read(buf)
		if err != nil || string(buf[:n]) != "u:"+msg {
			t.Fatalf("%s: %q %v", msg, buf[:n], err)
		}
	}
	ask(40000, v4(198, 51, 100, 9), 3478, "stun")
	ask(40000, v4(203, 0, 113, 5), 50123, "media")
	ask(40001, v4(203, 0, 113, 5), 50124, "other")
	o := f.openList()
	want := []string{"2 198.51.100.9:3478", "2 203.0.113.5:50123", "0 203.0.113.5:50124"}
	if fmt.Sprint(o) != fmt.Sprint(want) || tunStack.Stats.UDPRealtime.Load() != 2 {
		t.Fatalf("opens %v (want %v), realtime %d", o, want, tunStack.Stats.UDPRealtime.Load())
	}
}
