package e2e

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/dgram"
	"hstun/internal/proto"
)

func realtimeSessions(d *direct) (n int) {
	for _, s := range d.srv.SessionList() {
		if s.Realtime {
			n++
		}
	}
	return n
}

func echoOn(t *testing.T, as *dgram.Assoc, to proto.UDPDest, n int) {
	t.Helper()
	for i := range n {
		msg := fmt.Sprintf("rt %d", i)
		as.Send(dgram.Datagram{Addr: to, Data: []byte(msg)})
		got, err := recvWithin(as, 15*time.Second)
		if err != nil || string(got.Data) != "echo:"+msg {
			t.Fatalf("%d: %q %v", i, got.Data, err)
		}
	}
}

// A realtime association opens a second carrier session (ws and http), goes over
// it, the exit sees that session as realtime and coalesces on it; an ordinary
// association stays on the main session; the realtime session closes once it has
// been idle; the next realtime association opens a new one.
func TestRealtimeSession(t *testing.T) {
	defer client.SetRealtimeTiming(400*time.Millisecond, 50*time.Millisecond, 5*time.Second, time.Second)()
	for _, c := range []string{"ws", "http"} {
		t.Run(c, func(t *testing.T) {
			d := startDirectServerMut(t, []string{c}, false, 256, udpExitMut("on"))
			d.startClient(t, c, 1, d.tunnel, d.certPath)
			waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
			echo := udpEcho(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			plain, err := d.cli.OpenUDP(ctx, echo, 0)
			if err != nil {
				t.Fatal(err)
			}
			echoOn(t, plain, echo, 3)
			if d.cli.RealtimeSessions() != 0 || d.srv.Sessions() != 1 {
				t.Fatalf("an ordinary association opened a realtime session")
			}

			rt, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagRealtime)
			if err != nil {
				t.Fatal(err)
			}
			echoOn(t, rt, echo, 10)
			if d.cli.RealtimeSessions() != 1 || d.cli.Sessions() != 1 || d.srv.Sessions() != 2 {
				t.Fatalf("realtime sessions %d, main %d, at the exit %d", d.cli.RealtimeSessions(), d.cli.Sessions(), d.srv.Sessions())
			}
			waitFor(t, 5*time.Second, func() bool { return realtimeSessions(d) == 1 })
			st := d.cli.UDPStats()
			if st["realtime"] != 1 || st["realtime_on_session"] != 1 || st["realtime_sessions"] != 1 {
				t.Fatalf("entry stats %v", st)
			}
			// the plain association still works on the main session
			echoOn(t, plain, echo, 2)
			plain.Close()

			rt.Close()
			waitFor(t, 10*time.Second, func() bool { return d.cli.RealtimeSessions() == 0 && d.srv.Sessions() == 1 })

			again, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagRealtime)
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			echoOn(t, again, echo, 3)
			if d.cli.RealtimeSessions() != 1 {
				t.Fatal("the second realtime association did not get a realtime session")
			}
		})
	}
}

// On the chunk carrier no realtime session is opened: the association stays on
// the main session and works.
func TestRealtimeNotOnChunk(t *testing.T) {
	d := startDirectServerMut(t, []string{"http"}, false, 256, udpExitMut("on"))
	d.startClient(t, "chunk", 1, d.tunnel, d.certPath)
	waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
	echo := udpEcho(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t0 := time.Now()
	as, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagRealtime)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	if el := time.Since(t0); el > time.Second {
		t.Fatalf("opening waited %v on chunk", el)
	}
	echoOn(t, as, echo, 3)
	if d.cli.RealtimeSessions() != 0 || d.srv.Sessions() != 1 {
		t.Fatalf("a realtime session on chunk: %d / %d", d.cli.RealtimeSessions(), d.srv.Sessions())
	}
}

// When the exit refuses the extra session (max_sessions_per_key reached), the
// realtime association falls back to the main session, and later ones do not
// wait again for the retry pause.
func TestRealtimeSessionCapFallback(t *testing.T) {
	defer client.SetRealtimeTiming(time.Minute, 50*time.Millisecond, 3*time.Second, time.Minute)()
	d := startDirectServerMut(t, []string{"ws"}, false, 256, func(f *config.ServerFile) {
		f.SocksExit.UDP = "on"
		f.Server.MaxSessionsPerKey = 1
	})
	d.startClient(t, "ws", 1, d.tunnel, d.certPath)
	waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
	echo := udpEcho(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	as, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagRealtime)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	echoOn(t, as, echo, 3)
	t0 := time.Now()
	as2, err := d.cli.OpenUDP(ctx, echo, proto.UDPFlagRealtime)
	if err != nil {
		t.Fatal(err)
	}
	defer as2.Close()
	if el := time.Since(t0); el > 500*time.Millisecond {
		t.Fatalf("the second realtime association waited %v", el)
	}
	echoOn(t, as2, echo, 3)
	if d.cli.RealtimeSessions() != 0 || d.srv.Sessions() != 1 {
		t.Fatalf("sessions: realtime %d, exit %d", d.cli.RealtimeSessions(), d.srv.Sessions())
	}
}

// SOCKS5 UDP ASSOCIATE to a call port (3478, STUN) is opened as realtime by the
// entry's rule and goes over the realtime session.
func TestRealtimeRuleSocksCallPort(t *testing.T) {
	defer client.SetRealtimeTiming(time.Minute, 50*time.Millisecond, 5*time.Second, time.Second)()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 3478})
	if err != nil {
		t.Skip("127.0.0.1:3478 is busy:", err)
	}
	defer c.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteToUDP(append([]byte("echo:"), buf[:n]...), from)
		}
	}()
	d := startDirectServerMut(t, []string{"ws"}, false, 256, udpExitMut("on"))
	d.startClient(t, "ws", 1, d.tunnel, d.certPath)
	waitFor(t, 10*time.Second, func() bool { return d.cli.UDPLevel() == proto.UDPAll })
	_, u, rep := socksUDP(t, d.socks)
	if rep != 0 {
		t.Fatalf("UDP ASSOCIATE refused: %d", rep)
	}
	stun := proto.UDPDest{IP: c.LocalAddr().(*net.UDPAddr).AddrPort().Addr(), Port: 3478}
	if _, msg, err := socksUDPRoundTrip(u, stun, "binding"); err != nil || msg != "echo:binding" {
		t.Fatalf("round trip: %q %v", msg, err)
	}
	if st := d.cli.UDPStats(); st["realtime"] != 1 || st["realtime_on_session"] != 1 {
		t.Fatalf("entry stats %v", st)
	}
}
