//go:build linux

package tun

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// dnsQuery builds a one-question query for name (type A).
func dnsQuery(name string) []byte {
	q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, l := range splitName(name) {
		q = append(q, byte(len(l)))
		q = append(q, l...)
	}
	return append(q, 0, 0, 1, 0, 1)
}

func splitName(n string) []string {
	var out []string
	cur := ""
	for _, c := range n {
		if c == '.' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(c)
	}
	return append(out, cur)
}

// dnsAnswer is query q answered with one A record (name compressed to the question).
func dnsAnswer(q []byte, ip [4]byte, ttl uint32) []byte {
	a := append([]byte(nil), q...)
	a[2], a[3] = 0x81, 0x80
	a[7] = 1
	a = append(a, 0xC0, 12, 0, 1, 0, 1)
	a = binary.BigEndian.AppendUint32(a, ttl)
	return append(a, 0, 4, ip[0], ip[1], ip[2], ip[3])
}

func TestQueryNameAndAnswerIPs(t *testing.T) {
	q := dnsQuery("Bank.Example.IR")
	if got := queryName(q); got != "bank.example.ir" {
		t.Fatalf("queryName = %q", got)
	}
	for _, bad := range [][]byte{nil, q[:11], q[:14], append([]byte{0, 0, 1, 0, 0, 2}, q[6:]...)} {
		if got := queryName(bad); got != "" {
			t.Errorf("queryName of a bad query = %q", got)
		}
	}
	ips, ttl := answerIPv4s(dnsAnswer(q, [4]byte{203, 0, 113, 9}, 300))
	if len(ips) != 1 || ips[0] != netip.MustParseAddr("203.0.113.9") || ttl != 300 {
		t.Fatalf("answerIPv4s = %v %d", ips, ttl)
	}
	if ips, _ := answerIPv4s(dnsAnswer(q, [4]byte{1, 2, 3, 4}, 5)[:30]); len(ips) != 0 {
		t.Fatal("a cut answer produced addresses")
	}
}

func TestDirectRouteForRangesAndNames(t *testing.T) {
	fa, fb := pair(t)
	echo := echoServer(t)
	var tunnel, direct atomic.Int32
	var dnsTunnel, dnsDirect atomic.Int32
	mk := func(n *atomic.Int32) func(context.Context, string) (net.Conn, error) {
		return func(ctx context.Context, addr string) (net.Conn, error) {
			n.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo)
		}
	}
	st, err := New(Config{
		FD:         fa,
		DialTCP:    mk(&tunnel),
		DialDirect: mk(&direct),
		Direct:     func(ip netip.Addr) bool { return ip == netip.MustParseAddr("198.51.100.50") },
		DirectName: func(n string) bool { return len(n) > 3 && n[len(n)-3:] == ".ir" },
		DirectDNS: func(ctx context.Context, q []byte) ([]byte, error) {
			dnsDirect.Add(1)
			return dnsAnswer(q, [4]byte{203, 0, 113, 9}, 60), nil
		},
		DNS: func(ctx context.Context, q []byte) ([]byte, error) {
			dnsTunnel.Add(1)
			return dnsAnswer(q, [4]byte{192, 0, 2, 1}, 60), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev := device(t, fb)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ping := func(ip [4]byte) {
		t.Helper()
		c, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ip), Port: 443}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatalf("dial %v: %v", ip, err)
		}
		defer c.Close()
		_, _ = c.Write([]byte("hi"))
		b := make([]byte, 2)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Read(b); err != nil {
			t.Fatalf("read %v: %v", ip, err)
		}
	}
	ask := func(name string) []byte {
		t.Helper()
		u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{1, 1, 1, 1}), Port: 53}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		_, _ = u.Write(dnsQuery(name))
		_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 512)
		n, err := u.Read(buf)
		if err != nil {
			t.Fatalf("dns %s: %v", name, err)
		}
		return buf[:n]
	}

	ping([4]byte{198, 51, 100, 50}) // in the list: direct
	ping([4]byte{198, 51, 100, 51}) // not: the tunnel
	if direct.Load() != 1 || tunnel.Load() != 1 {
		t.Fatalf("direct %d tunnel %d, want 1 and 1", direct.Load(), tunnel.Load())
	}
	// an .ir name is asked outside the tunnel and its address is then direct, though it is in no list
	if ips, _ := answerIPv4s(ask("shop.example.ir")); len(ips) != 1 || ips[0] != netip.MustParseAddr("203.0.113.9") {
		t.Fatal("the direct answer did not come back")
	}
	ask("example.com")
	if dnsDirect.Load() != 1 || dnsTunnel.Load() != 1 {
		t.Fatalf("dns direct %d tunnel %d, want 1 and 1", dnsDirect.Load(), dnsTunnel.Load())
	}
	ping([4]byte{203, 0, 113, 9})
	if direct.Load() != 2 || st.Stats.TCPDirect.Load() != 2 || st.Stats.DNSDirect.Load() != 1 {
		t.Fatalf("after the name: direct %d, stats %d/%d", direct.Load(), st.Stats.TCPDirect.Load(), st.Stats.DNSDirect.Load())
	}
}
