package e2e

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"hstun/internal/config"
	"hstun/internal/dgram"
	"hstun/internal/proto"
	"hstun/internal/socks5"
)

// udpEcho answers every datagram with "echo:" + it.
func udpEcho(t *testing.T) proto.UDPDest {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteToUDP(append([]byte("echo:"), buf[:n]...), from)
		}
	}()
	ap := c.LocalAddr().(*net.UDPAddr).AddrPort()
	return proto.UDPDest{IP: ap.Addr(), Port: ap.Port()}
}

func udpExitMut(mode string) func(*config.ServerFile) {
	return func(f *config.ServerFile) { f.SocksExit.UDP = mode }
}

func recvWithin(as *dgram.Assoc, d time.Duration) (dgram.Datagram, error) {
	ch := make(chan dgram.Datagram, 1)
	errc := make(chan error, 1)
	go func() {
		v, err := as.Recv()
		if err != nil {
			errc <- err
			return
		}
		ch <- v
	}()
	select {
	case v := <-ch:
		return v, nil
	case err := <-errc:
		return dgram.Datagram{}, err
	case <-time.After(d):
		return dgram.Datagram{}, context.DeadlineExceeded
	}
}

// UDP echo and a DNS-flagged association through a local exit, on every carrier.
func TestUDPThroughEveryCarrier(t *testing.T) {
	for _, c := range []struct{ name, srv string }{{"ws", "ws"}, {"http", "http"}, {"chunk", "http"}} {
		t.Run(c.name, func(t *testing.T) {
			d := startDirectServerMut(t, []string{c.srv}, false, 256, udpExitMut("on"))
			d.startClient(t, c.name, 1, d.tunnel, d.certPath)
			waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
			echo := udpEcho(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			as, err := d.cli.OpenUDP(ctx, echo, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer as.Close()
			for i := range 20 {
				msg := fmt.Sprintf("datagram %d", i)
				as.Send(dgram.Datagram{Addr: echo, Data: []byte(msg)})
				got, err := recvWithin(as, 15*time.Second)
				if err != nil || got.Addr != echo || string(got.Data) != "echo:"+msg {
					t.Fatalf("%d: %v %q %v", i, got.Addr, got.Data, err)
				}
			}
			// a big datagram (the frame is split across carrier messages)
			big := make([]byte, 16000)
			as.Send(dgram.Datagram{Addr: echo, Data: big})
			if got, err := recvWithin(as, 15*time.Second); err != nil || len(got.Data) != len(big)+5 {
				t.Fatalf("big datagram: %d %v", len(got.Data), err)
			}
			// DNS: the first datagram travels with the open header, one round trip
			dns, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagDNS)
			if err != nil {
				t.Fatal(err)
			}
			defer dns.Close()
			dns.Send(dgram.Datagram{Addr: echo, Data: []byte("query")})
			if got, err := recvWithin(dns, 15*time.Second); err != nil || string(got.Data) != "echo:query" {
				t.Fatalf("dns: %q %v", got.Data, err)
			}
			st := d.srv.UDPStats()
			if len(st) != 1 || st[0].Assocs != 2 || st[0].DatagramsIn < 22 {
				t.Fatalf("exit stats %+v", st)
			}
		})
	}
}

// socksUDP does a UDP ASSOCIATE and returns the control connection and the relay.
func socksUDP(t *testing.T, socksAddr string) (net.Conn, *net.UDPConn, byte) {
	t.Helper()
	c, err := net.DialTimeout("tcp", socksAddr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = c.Write([]byte{5, 1, 0})
	var r [2]byte
	if _, err := io.ReadFull(c, r[:]); err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil {
		t.Fatal(err)
	}
	if rep[1] != 0 {
		return c, nil, rep[1]
	}
	_ = c.SetDeadline(time.Time{})
	relay := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: int(rep[8])<<8 | int(rep[9])}
	u, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return c, u, 0
}

func socksUDPRoundTrip(u *net.UDPConn, to proto.UDPDest, msg string) (proto.UDPDest, string, error) {
	pkt, _ := socks5.AppendUDP(nil, to, []byte(msg))
	if _, err := u.Write(pkt); err != nil {
		return proto.UDPDest{}, "", err
	}
	_ = u.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 65535)
	n, err := u.Read(buf)
	if err != nil {
		return proto.UDPDest{}, "", err
	}
	from, data, err := socks5.ParseUDP(buf[:n])
	return from, string(data), err
}

func TestSocksUDPAssociateDirect(t *testing.T) {
	d := startDirectServerMut(t, []string{"ws"}, false, 256, udpExitMut("on"))
	d.startClient(t, "ws", 1, d.tunnel, d.certPath)
	waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
	echo := udpEcho(t)
	ctrl, u, rep := socksUDP(t, d.socks)
	if rep != 0 {
		t.Fatalf("UDP ASSOCIATE refused: %d", rep)
	}
	for i := range 5 {
		from, data, err := socksUDPRoundTrip(u, echo, fmt.Sprint("m", i))
		if err != nil || from != echo || data != fmt.Sprint("echo:m", i) {
			t.Fatalf("%d: %v %q %v", i, from, data, err)
		}
	}
	// QUIC (port 443) is blocked by default, fragments are dropped
	pkt, _ := socks5.AppendUDP(nil, proto.UDPDest{IP: echo.IP, Port: 443}, []byte("quic"))
	_, _ = u.Write(pkt)
	frag, _ := socks5.AppendUDP(nil, echo, []byte("frag"))
	frag[2] = 1
	_, _ = u.Write(frag)
	// another socket of the same host may not use the client's relay
	stranger, _ := net.DialUDP("udp", nil, u.RemoteAddr().(*net.UDPAddr))
	defer stranger.Close()
	pkt, _ = socks5.AppendUDP(nil, echo, []byte("stranger"))
	_, _ = stranger.Write(pkt)
	waitFor(t, 5*time.Second, func() bool { return d.cli.UDPStats()["denied"] >= 3 })
	_ = stranger.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := stranger.Read(make([]byte, 100)); err == nil {
		t.Fatal("the stranger got an answer")
	}
	// the client named port 0, so the relay took the first sender: a second sender
	// of the same IP (another local program, audit F3-02) ends the association
	_ = ctrl.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := ctrl.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("the association survived a second sender: %v", err)
	}
	// closing the control connection ends the association
	ctrl.Close()
	time.Sleep(200 * time.Millisecond)
	if _, _, err := socksUDPRoundTrip(u, echo, "late"); err == nil {
		t.Fatal("the relay kept working after the control connection closed")
	}
}

// Reverse mode (the server is the entry) with the default udp = "dns": only port
// 53 goes through; other ports are dropped at the entry.
func TestSocksUDPAssociateReverseDNSOnly(t *testing.T) {
	e := startServer(t, []string{"ws"})
	e.startClient(t, "ws", 1, e.tunnel, e.certPath)
	var u *net.UDPConn
	waitFor(t, 10*time.Second, func() bool { // until the exit's announcement has arrived
		var rep byte
		_, u, rep = socksUDP(t, e.socks)
		return rep == 0
	})
	echo := udpEcho(t)
	if _, _, err := socksUDPRoundTrip(u, echo, "x"); err == nil {
		t.Fatal("a non-53 datagram went through a dns-only exit")
	}
}

// An exit that announces no UDP (udp = "off", or a release before UDP): UDP
// ASSOCIATE is refused with "command not supported", TCP is untouched.
func TestSocksUDPAssociateRefusedWithoutUDPExit(t *testing.T) {
	d := startDirectServerMut(t, []string{"ws"}, false, 256, udpExitMut("off"))
	d.startClient(t, "ws", 1, d.tunnel, d.certPath)
	time.Sleep(300 * time.Millisecond) // the capability stream has arrived by now
	if d.cli.UDPLevel() != proto.UDPNone {
		t.Fatal("udp announced with udp off")
	}
	if _, _, rep := socksUDP(t, d.socks); rep != socks5.CmdNotSupported {
		t.Fatalf("UDP ASSOCIATE reply %d, want %d", rep, socks5.CmdNotSupported)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := d.cli.OpenUDP(ctx, proto.UDPDest{IP: netip.MustParseAddr("127.0.0.1"), Port: 53}, proto.UDPFlagDNS); err == nil {
		t.Fatal("a UDP stream was opened to an exit that does not carry UDP")
	}
	if err := roundTrip(d.fwd, 64<<10); err != nil {
		t.Fatal(err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}
