package e2e

import (
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"hstun/internal/proto"
	"hstun/internal/socks5"
)

// socksHello does the greeting with the given methods (and credentials for method 2) and returns the method chosen.
func socksHello(t *testing.T, c net.Conn, methods []byte, user, pass string) (byte, byte) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = c.Write(append([]byte{5, byte(len(methods))}, methods...))
	var r [2]byte
	if _, err := io.ReadFull(c, r[:]); err != nil {
		t.Fatal(err)
	}
	if r[1] != 2 {
		return r[1], 0
	}
	b := append([]byte{1, byte(len(user))}, user...)
	b = append(append(b, byte(len(pass))), pass...)
	_, _ = c.Write(b)
	if _, err := io.ReadFull(c, r[:]); err != nil {
		return 2, 0xFF
	}
	return 2, r[1]
}

// Audit F3-02: with username/password set, the local SOCKS5 refuses programs without them.
func TestSocksUsernamePassword(t *testing.T) {
	d := startDirectServer(t, []string{"ws"}, false)
	cfg := d.clientCfg("ws", 1, d.tunnel, d.certPath)
	cfg.Socks.Username, cfg.Socks.Password = "u", "s3cret"
	d.startClientCfg(t, cfg)

	c, _ := net.Dial("tcp", d.socks)
	if m, _ := socksHello(t, c, []byte{0}, "", ""); m != 0xFF {
		t.Fatalf("a client without credentials got method %d", m)
	}
	c.Close()
	c, _ = net.Dial("tcp", d.socks)
	if m, st := socksHello(t, c, []byte{0, 2}, "u", "wrong"); m != 2 || st == 0 {
		t.Fatalf("wrong password: method %d status %d", m, st)
	}
	c.Close()

	c, _ = net.Dial("tcp", d.socks)
	defer c.Close()
	if m, st := socksHello(t, c, []byte{0, 2}, "u", "s3cret"); m != 2 || st != 0 {
		t.Fatalf("right password: method %d status %d", m, st)
	}
	host, port, _ := net.SplitHostPort(d.echo)
	var p int
	_, _ = fmt.Sscan(port, &p)
	_, _ = c.Write(append(append([]byte{5, 1, 0, 1}, net.ParseIP(host).To4()...), byte(p>>8), byte(p)))
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil || rep[1] != 0 {
		t.Fatalf("connect: %v % x", err, rep)
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = c.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo: %q %v", buf, err)
	}
}

// A client that names its UDP port keeps the association; other senders are only dropped.
func TestSocksUDPAssociateNamedPort(t *testing.T) {
	d := startDirectServerMut(t, []string{"ws"}, false, 256, udpExitMut("on"))
	d.startClient(t, "ws", 1, d.tunnel, d.certPath)
	waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
	echo := udpEcho(t)
	u, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	port := u.LocalAddr().(*net.UDPAddr).Port
	ctrl, err := net.Dial("tcp", d.socks)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	if m, _ := socksHello(t, ctrl, []byte{0}, "", ""); m != 0 {
		t.Fatalf("method %d", m)
	}
	_, _ = ctrl.Write([]byte{5, 3, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)})
	var rep [10]byte
	if _, err := io.ReadFull(ctrl, rep[:]); err != nil || rep[1] != 0 {
		t.Fatalf("associate: %v % x", err, rep)
	}
	relay := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: int(rep[8])<<8 | int(rep[9])}
	stranger, _ := net.DialUDP("udp", nil, relay)
	defer stranger.Close()
	pkt, _ := socks5.AppendUDP(nil, echo, []byte("stranger"))
	_, _ = stranger.Write(pkt) // first, before the client: it must not take the relay
	waitFor(t, 5*time.Second, func() bool { return d.cli.UDPStats()["denied"] >= 1 })
	pkt, _ = socks5.AppendUDP(nil, echo, []byte("me"))
	_, _ = u.WriteToUDP(pkt, relay)
	_ = u.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 2048)
	n, err := u.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, data, err := socks5.ParseUDP(buf[:n]); err != nil || string(data) != "echo:me" {
		t.Fatalf("answer %q %v", data, err)
	}
}
