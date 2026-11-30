package exit

import (
	"context"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"hstun/internal/config"
	"hstun/internal/mux"
	"hstun/internal/proto"
)

// tarpit accepts and never reads, with a small receive buffer (audit F2-01).
func tarpit(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.(*net.TCPConn).SetReadBuffer(4096)
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		for _, c := range held {
			_ = c.Close()
		}
		mu.Unlock()
	})
	return l
}

// session wires one exit session for key the way server.runSession does.
func session(t *testing.T, x *Exit, key string) *yamux.Session {
	t.Helper()
	cl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	go func() {
		c, err := cl.Accept()
		if err != nil {
			return
		}
		opts, done := x.MuxOptions(key)
		defer done()
		ms, err := mux.Listener(c, 25*time.Second, opts...)
		if err != nil {
			return
		}
		_ = x.ServeSession(context.Background(), ms, Session{Key: key})
	}()
	cc, err := net.Dial("tcp", cl.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mux.Dialer(cc, 25*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// The auditor's measurement (F2-01): one session, 64 forward streams to a target
// that never reads, the client pushing as fast as the windows allow. Before the
// budget the exit's heap grew by about 2 MiB per stream (131 MiB here, 525 MiB
// for 256 streams); with the default per-key budget it stays near 64 MiB.
func TestStreamBufferMemoryBounded(t *testing.T) {
	const N = 64
	tl := tarpit(t)
	x := New([]config.Forward{{Name: "x1", Target: tl.Addr().String()}}, config.SocksExit{}, time.Minute, 256)
	cs := session(t, x, "k1")
	runtime.GC()
	var m0 runtime.MemStats
	runtime.ReadMemStats(&m0)
	buf := make([]byte, 64<<10)
	for i := 0; i < N; i++ {
		st, err := cs.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.WriteOpen(st, proto.OpenHeader{Kind: proto.KindForward, Payload: "x1"}); err != nil {
			t.Fatal(err)
		}
		go func() {
			r := make([]byte, 1)
			_, _ = st.Read(r)
			for {
				_ = st.SetWriteDeadline(time.Now().Add(3 * time.Second))
				if _, err := st.Write(buf); err != nil {
					return
				}
			}
		}()
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && x.Budget().Refused() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(time.Second)
	runtime.GC()
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	d := float64(int64(m1.HeapInuse)-int64(m0.HeapInuse)) / (1 << 20)
	t.Logf("heap in use grew by %.1f MiB for %d streams (%.2f MiB/stream), budget holds %.1f MiB, %d streams reset",
		d, N, d/N, float64(x.Budget().Used())/(1<<20), x.Budget().Refused())
	if used := x.Budget().Used(); used > DefaultBufferPerKey {
		t.Fatalf("budget holds %d bytes, over the per-key %d", used, DefaultBufferPerKey)
	}
	if x.Budget().Refused() == 0 {
		t.Fatal("no stream was reset: the budget did not apply")
	}
	if limit := float64(DefaultBufferPerKey>>20) + 24; d > limit {
		t.Fatalf("heap grew by %.1f MiB, want under %.0f MiB", d, limit)
	}
}

// A stream refused by the budget is reset, and the key's other streams keep
// working; another key is not affected at all.
func TestBufferBudgetPerKeyAndTotal(t *testing.T) {
	tl := tarpit(t)
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				b := make([]byte, 32<<10)
				for {
					n, err := c.Read(b)
					if n > 0 {
						_, _ = c.Write(b[:n])
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	x := New([]config.Forward{{Name: "pit", Target: tl.Addr().String()}, {Name: "echo", Target: echo.Addr().String()}}, config.SocksExit{}, time.Minute, 256)
	x.SetLimits(Limits{BufferPerKey: 4 << 20, BufferTotal: 6 << 20})
	bad := session(t, x, "bad")
	good := session(t, x, "good")
	buf := make([]byte, 64<<10)
	for i := 0; i < 8; i++ {
		st, err := bad.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		_ = proto.WriteOpen(st, proto.OpenHeader{Kind: proto.KindForward, Payload: "pit"})
		go func() {
			_, _ = proto.ReadReply(st)
			for {
				_ = st.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if _, err := st.Write(buf); err != nil {
					return
				}
			}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && x.Budget().Refused() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if x.Budget().Refused() == 0 {
		t.Fatal("the bad key was never refused")
	}
	if u := x.Budget().UsedBy("bad"); u > 4<<20 {
		t.Fatalf("bad key holds %d bytes, over its 4 MiB", u)
	}
	// the good key still moves data
	st, err := good.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(5 * time.Second))
	if err := proto.WriteOpen(st, proto.OpenHeader{Kind: proto.KindForward, Payload: "echo"}); err != nil {
		t.Fatal(err)
	}
	if code, err := proto.ReadReply(st); err != nil || code != proto.ReplyOK {
		t.Fatalf("good key: reply %d %v", code, err)
	}
	msg := make([]byte, 1<<20)
	go func() { _, _ = st.Write(msg) }()
	got := 0
	r := make([]byte, 64<<10)
	for got < len(msg) {
		n, err := st.Read(r)
		got += n
		if err != nil {
			t.Fatalf("good key: echo stopped after %d bytes: %v", got, err)
		}
	}
	if u := x.Budget().Used(); u > 6<<20+256<<10 {
		t.Fatalf("total %d bytes, over 6 MiB", u)
	}
}

// Streams are capped per key across all its sessions (audit F2-01: 16 sessions
// x 256 streams let one key hold 4096 sockets), and another key still gets its own.
func TestStreamsPerKeyAcrossSessions(t *testing.T) {
	tl := tarpit(t)
	x := New([]config.Forward{{Name: "x1", Target: tl.Addr().String()}}, config.SocksExit{}, time.Minute, 256)
	x.SetLimits(Limits{MaxStreamsPerKey: 3, MaxStreams: 5})
	open := func(s *yamux.Session) error {
		st, err := s.OpenStream()
		if err != nil {
			return err
		}
		_ = st.SetDeadline(time.Now().Add(3 * time.Second))
		if err := proto.WriteOpen(st, proto.OpenHeader{Kind: proto.KindForward, Payload: "x1"}); err != nil {
			return err
		}
		code, err := proto.ReadReply(st)
		if err != nil {
			return err
		}
		if code != proto.ReplyOK {
			return net.ErrClosed
		}
		return nil
	}
	a1, a2, b := session(t, x, "a"), session(t, x, "a"), session(t, x, "b")
	for i, s := range []*yamux.Session{a1, a2, a1} {
		if err := open(s); err != nil {
			t.Fatalf("stream %d of key a: %v", i, err)
		}
	}
	if err := open(a2); err == nil {
		t.Fatal("a 4th stream of key a across two sessions was accepted")
	}
	if err := open(b); err != nil {
		t.Fatalf("key b: %v", err)
	}
	if err := open(b); err != nil {
		t.Fatalf("key b, 2nd: %v", err)
	}
	if err := open(b); err == nil {
		t.Fatal("total cap of 5 not enforced")
	}
	if x.Capped() != 2 {
		t.Fatalf("capped = %d, want 2", x.Capped())
	}
}
