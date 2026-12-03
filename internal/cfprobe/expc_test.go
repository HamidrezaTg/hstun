package cfprobe

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// timeProxy swallows a connection once it was idle for idle or lived for life
// (0 = no such limit); the sockets stay open.
func timeProxy(t *testing.T, target string, idle, life time.Duration) string {
	t.Helper()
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
			go func() {
				s, err := net.Dial("tcp", target)
				if err != nil {
					c.Close()
					return
				}
				born := time.Now()
				var last atomic.Int64
				last.Store(born.UnixNano())
				dead := func() bool {
					return (idle > 0 && time.Since(time.Unix(0, last.Load())) > idle) || (life > 0 && time.Since(born) > life)
				}
				var swallowed atomic.Bool
				pump := func(dst, src net.Conn) {
					defer dst.Close()
					defer src.Close()
					buf := make([]byte, 4096)
					for {
						n, err := src.Read(buf)
						if n > 0 {
							if swallowed.Load() || dead() {
								swallowed.Store(true)
								continue
							}
							last.Store(time.Now().UnixNano())
							if _, err := dst.Write(buf[:n]); err != nil {
								return
							}
						}
						if err != nil {
							return
						}
					}
				}
				go pump(s, c)
				pump(c, s)
			}()
		}
	}()
	return l.Addr().String()
}

func TestIdleCutIsFound(t *testing.T) {
	origin, ca := startResponder(t)
	edge := timeProxy(t, origin, 2*time.Second, 0)
	tt := edgeTester(t, edge, ca, nil)
	v := Variant{Factor: "base", ALPN: "http/1.1"}
	short := tt.idle(context.Background(), v, time.Second)
	long := tt.idle(context.Background(), v, 3*time.Second)
	if short.Cut || short.Outcome != "ok" {
		t.Errorf("1 s idle must survive a 2 s limit: %+v", short)
	}
	if !long.Cut || long.Mode != "blackhole" {
		t.Errorf("3 s idle must be cut silently: %+v", long)
	}
}

func TestLifetimeCutAndWarmedConnection(t *testing.T) {
	origin, ca := startResponder(t)
	edge := timeProxy(t, origin, 0, 3*time.Second)
	tt := edgeTester(t, edge, ca, func(c *Config) { c.Stall = 800 * time.Millisecond })
	v := Variant{Factor: "base", ALPN: "http/1.1"}
	r := tt.lifetime(context.Background(), v, 8*time.Second, 0)
	if !r.Cut {
		t.Fatalf("lifetime: no cut: %+v", r)
	}
	if a := r.Metrics["alive_s"]; a < 1.5 || a > 4.5 {
		t.Errorf("alive %.1f s, want about 3 s", a)
	}
	e := tt.lifeEcho(context.Background(), v, 8*time.Second)
	if !e.Cut || e.Metrics["alive_s"] > 5 {
		t.Errorf("echo lifetime: %+v", e)
	}
}

func TestLifetimeNoCut(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, -1, -1, false)
	tt := edgeTester(t, edge, ca, nil)
	r := tt.lifetime(context.Background(), Variant{ALPN: "http/1.1"}, 3*time.Second, 16<<10)
	if r.Cut || r.Outcome != "ok" {
		t.Errorf("%+v", r)
	}
	e := tt.lifeEcho(context.Background(), Variant{ALPN: "http/1.1"}, 3*time.Second)
	if e.Cut || e.Outcome != "ok" || e.Metrics["echoed"] < 128 {
		t.Errorf("%+v", e)
	}
}
