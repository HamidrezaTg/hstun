package exit

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/config"
	"hstun/internal/dgram"
	"hstun/internal/proto"
)

// udpEcho answers every datagram with "echo:" + it and remembers the last sender.
func udpEcho(t *testing.T) (*net.UDPConn, *atomic.Pointer[net.UDPAddr]) {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var last atomic.Pointer[net.UDPAddr]
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			last.Store(from)
			_, _ = c.WriteToUDP(append([]byte("echo:"), buf[:n]...), from)
		}
	}()
	return c, &last
}

func destOf(c *net.UDPConn) proto.UDPDest {
	return proto.UDPDest{IP: c.LocalAddr().(*net.UDPAddr).AddrPort().Addr(), Port: uint16(c.LocalAddr().(*net.UDPAddr).Port)}
}

// openUDP serves one KindUDP stream on x and returns the entry's association.
func openUDP(t *testing.T, x *Exit, key string, flags byte, first proto.UDPDest) *dgram.Assoc {
	t.Helper()
	a, b := net.Pipe()
	go x.handle(context.Background(), b, Session{Key: key})
	p, err := proto.UDPOpenPayload(flags, first)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteOpen(a, proto.OpenHeader{Kind: proto.KindUDP, Payload: p}); err != nil {
		t.Fatal(err)
	}
	as := dgram.New(a, dgram.Options{ExpectReply: true, QueueLen: 1024})
	t.Cleanup(as.Close)
	return as
}

func recvTimeout(as *dgram.Assoc, d time.Duration) (dgram.Datagram, error) {
	type r struct {
		d   dgram.Datagram
		err error
	}
	ch := make(chan r, 1)
	go func() { d, err := as.Recv(); ch <- r{d, err} }()
	select {
	case v := <-ch:
		return v.d, v.err
	case <-time.After(d):
		return dgram.Datagram{}, context.DeadlineExceeded
	}
}

func ended(as *dgram.Assoc, d time.Duration) bool {
	select {
	case <-as.Done():
		return true
	case <-time.After(d):
		return false
	}
}

func udpExit(mode string, denyPrivate bool) *Exit {
	return New(nil, config.SocksExit{Enabled: true, DenyPrivate: denyPrivate, UDP: mode}, time.Minute, 16)
}

func TestUDPEchoByAddressAndName(t *testing.T) {
	x := udpExit("on", false)
	x.lookup = func(ctx context.Context, h string) ([]net.IP, error) {
		if h == "echo.test" {
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: h}
	}
	e1, _ := udpEcho(t)
	e2, _ := udpEcho(t)
	d1, d2 := destOf(e1), destOf(e2)
	byName := proto.UDPDest{Name: "echo.test", Port: d2.Port}
	as := openUDP(t, x, "k01", 0, d1)
	for i, d := range []proto.UDPDest{d1, byName, d1, byName} {
		as.Send(dgram.Datagram{Addr: d, Data: []byte("hello")})
		got, err := recvTimeout(as, 3*time.Second)
		if err != nil || got.Addr != d || string(got.Data) != "echo:hello" {
			t.Fatalf("%d: %v %q %v (want from %v)", i, got.Addr, got.Data, err, d)
		}
	}
	waitUntil(t, func() bool {
		st := x.UDPStats()
		return len(st) == 1 && st[0].Key == "k01" && st[0].Assocs == 1 && st[0].Active == 1 && st[0].DatagramsIn == 4 && st[0].DatagramsOut == 4
	})
	// a name that does not resolve is dropped, the association stays
	as.Send(dgram.Datagram{Addr: proto.UDPDest{Name: "nope.test", Port: 9}, Data: []byte("x")})
	as.Send(dgram.Datagram{Addr: d1, Data: []byte("again")})
	if got, err := recvTimeout(as, 3*time.Second); err != nil || string(got.Data) != "echo:again" {
		t.Fatalf("after a bad name: %q %v", got.Data, err)
	}
	as.Close()
	waitUntil(t, func() bool { return x.UDPStats()[0].Active == 0 })
}

func waitUntil(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func TestUDPPolicy(t *testing.T) {
	e, _ := udpEcho(t)
	echo := destOf(e)
	ip := func(s string, port uint16) proto.UDPDest {
		return proto.UDPDest{IP: netip.MustParseAddr(s), Port: port}
	}

	refusedOpen := func(x *Exit, d proto.UDPDest) bool {
		as := openUDP(t, x, "k", 0, d)
		return ended(as, 2*time.Second) && as.Err() == dgram.ErrRefused
	}
	// the SOCKS exit off, or udp off: no UDP at all, and nothing announced
	for _, x := range []*Exit{New(nil, config.SocksExit{UDP: "on"}, time.Minute, 16), udpExit("off", false)} {
		if !refusedOpen(x, echo) || strings.Contains(x.Caps(), "udp") || x.Caps() != proto.CapPadding {
			t.Fatalf("UDP served or announced with UDP off (caps %q)", x.Caps())
		}
	}
	if c := udpExit("", true).Caps(); c != "pad1 udp53" {
		t.Fatalf("default caps %q", c)
	}
	if c := udpExit("on", true).Caps(); c != "pad1 udp" {
		t.Fatalf("on caps %q", c)
	}
	// dns: port 53 only, for the open and for every datagram
	x := udpExit("dns", false)
	if !refusedOpen(x, echo) {
		t.Fatal("dns mode opened a non-53 association")
	}
	as := openUDP(t, x, "k", proto.UDPFlagDNS, ip("127.0.0.1", 53))
	as.Send(dgram.Datagram{Addr: echo, Data: []byte("x")})
	if _, err := recvTimeout(as, 300*time.Millisecond); err == nil {
		t.Fatal("dns mode carried a datagram to another port")
	}
	waitUntil(t, func() bool { return x.UDPStats()[0].Denied == 1 })
	// deny_private (the default) refuses loopback and private addresses
	x = udpExit("on", true)
	for _, d := range []proto.UDPDest{echo, ip("10.0.0.1", 53), ip("192.168.1.1", 53), ip("100.64.0.1", 53), ip("::1", 53), ip("fe80::1", 53)} {
		if !refusedOpen(x, d) {
			t.Fatalf("deny_private let %v through", d)
		}
	}
	// multicast, broadcast and unspecified are refused even without deny_private, and port 0 always
	x = udpExit("on", false)
	for _, d := range []proto.UDPDest{ip("224.0.0.251", 5353), ip("239.255.255.250", 1900), ip("255.255.255.255", 67), ip("0.0.0.0", 53), ip("ff02::1", 53), ip("8.8.8.8", 0)} {
		if !refusedOpen(x, d) {
			t.Fatalf("%v was allowed", d)
		}
	}
	// allow_ports limits the ports UDP may use (53 stays)
	x = New(nil, config.SocksExit{Enabled: true, UDP: "on", AllowPorts: []int{443}}, time.Minute, 16)
	if !refusedOpen(x, echo) || refusedOpen(x, ip("127.0.0.1", 53)) || refusedOpen(x, ip("127.0.0.1", 443)) {
		t.Fatal("allow_ports not applied to UDP")
	}
}

func TestUDPLimitsPerKey(t *testing.T) {
	e, _ := udpEcho(t)
	echo := destOf(e)
	x := udpExit("on", false)
	x.SetUDPLimits(2, 10)
	a1 := openUDP(t, x, "u1", 0, echo)
	a2 := openUDP(t, x, "u1", 0, echo)
	waitUntil(t, func() bool { return len(x.UDPStats()) == 1 && x.UDPStats()[0].Active == 2 })
	a3 := openUDP(t, x, "u1", 0, echo)
	if !ended(a3, 2*time.Second) || a3.Err() != dgram.ErrRefused {
		t.Fatal("a third association was allowed with max 2")
	}
	other := openUDP(t, x, "u2", 0, echo) // another key has its own budget
	other.Send(dgram.Datagram{Addr: echo, Data: []byte("x")})
	if _, err := recvTimeout(other, 3*time.Second); err != nil {
		t.Fatalf("another key was limited: %v", err)
	}
	// packets per second: a burst of 200 gets the bucket (64) through, the rest is dropped
	for i := range 200 {
		a1.Send(dgram.Datagram{Addr: echo, Data: []byte("p")})
		if i%10 == 0 {
			time.Sleep(time.Millisecond) // let the queues move: this tests the rate, not the queues
		}
	}
	time.Sleep(300 * time.Millisecond)
	var st UDPStats
	for _, s := range x.UDPStats() {
		if s.Key == "u1" {
			st = s
		}
	}
	if st.Denied < 100 || st.DatagramsOut > 100 || st.Refused != 1 || st.Drops != 0 {
		t.Fatalf("packet rate not limited: %+v", st)
	}
	a2.Close()
}

func TestUDPIdleTimeouts(t *testing.T) {
	e, _ := udpEcho(t)
	echo := destOf(e)
	x := udpExit("on", false)
	x.udpIdle = udpTimeouts{dns: 100 * time.Millisecond, normal: 400 * time.Millisecond, realtime: 1200 * time.Millisecond}
	start := time.Now()
	dns := openUDP(t, x, "k", proto.UDPFlagDNS, proto.UDPDest{IP: echo.IP, Port: 53})
	normal := openUDP(t, x, "k", 0, echo)
	rt := openUDP(t, x, "k", proto.UDPFlagRealtime, echo)
	if !ended(dns, time.Second) {
		t.Fatal("a quiet DNS association stayed open")
	}
	if d := time.Since(start); d > 350*time.Millisecond {
		t.Fatalf("the DNS association closed after %v", d)
	}
	if ended(normal, 100*time.Millisecond) {
		t.Fatal("a normal association closed at the DNS timeout")
	}
	if !ended(normal, time.Second) {
		t.Fatal("a quiet association stayed open")
	}
	if ended(rt, 200*time.Millisecond) {
		t.Fatal("a realtime association closed at the normal timeout")
	}
	// traffic keeps it open past its timeout
	for range 8 {
		rt.Send(dgram.Datagram{Addr: echo, Data: []byte("k")})
		time.Sleep(200 * time.Millisecond)
	}
	if ended(rt, 0) {
		t.Fatal("a busy realtime association was closed")
	}
	if !ended(rt, 3*time.Second) {
		t.Fatal("a quiet realtime association stayed open")
	}
}

// Datagrams from an address the association never sent to are dropped: the
// exit's socket is not an open port for the world.
func TestUDPRepliesOnlyFromDestinations(t *testing.T) {
	e, last := udpEcho(t)
	echo := destOf(e)
	x := udpExit("on", false)
	as := openUDP(t, x, "k", 0, echo)
	as.Send(dgram.Datagram{Addr: echo, Data: []byte("hi")})
	if _, err := recvTimeout(as, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	stranger, err := net.DialUDP("udp", nil, last.Load())
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	_, _ = stranger.Write([]byte("spoof"))
	if d, err := recvTimeout(as, 300*time.Millisecond); err == nil {
		t.Fatalf("a stranger's datagram reached the entry: %q", d.Data)
	}
	waitUntil(t, func() bool { return x.UDPStats()[0].Denied >= 1 })
}
