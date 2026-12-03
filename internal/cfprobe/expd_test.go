package cfprobe

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

// rateProxy accepts every connection but swallows the ones beyond `per` per
// second (a handshake that never completes).
func rateProxy(t *testing.T, target string, per int) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var sec int64
	var n int
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if now := time.Now().Unix(); now != sec {
				sec, n = now, 0
			}
			n++
			over := n > per
			mu.Unlock()
			if over {
				go func() {
					buf := make([]byte, 1024)
					for {
						if _, err := c.Read(buf); err != nil {
							c.Close()
							return
						}
					}
				}()
				continue
			}
			go func() {
				s, err := net.Dial("tcp", target)
				if err != nil {
					c.Close()
					return
				}
				go func() {
					defer s.Close()
					defer c.Close()
					buf := make([]byte, 4096)
					for {
						n, err := c.Read(buf)
						if n > 0 {
							s.Write(buf[:n])
						}
						if err != nil {
							return
						}
					}
				}()
				buf := make([]byte, 4096)
				for {
					n, err := s.Read(buf)
					if n > 0 {
						c.Write(buf[:n])
					}
					if err != nil {
						c.Close()
						return
					}
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestRateLimitIsSeen(t *testing.T) {
	origin, ca := startResponder(t)
	edge := rateProxy(t, origin, 8)
	tt := edgeTester(t, edge, ca, func(c *Config) {
		c.DLevels = []int{3, 30}
		c.DSecs = 3
		c.Cooldown = 150 * time.Millisecond
		c.TLSTimeout = 600 * time.Millisecond
	})
	res := tt.ExpD(context.Background())
	if len(res) != 2 {
		t.Fatalf("%d results", len(res))
	}
	for _, r := range res {
		k := int(r.Metrics["k"])
		switch k {
		case 3:
			if r.Cut || r.Metrics["fail"] != 0 {
				t.Errorf("3/s must pass: %+v", r.Metrics)
			}
		case 30:
			if !r.Cut || r.Metrics["timeouts"] < 20 {
				t.Errorf("30/s must lose connections to timeouts: %+v", r.Metrics)
			}
		}
	}
}

func TestBudgetIsNeverExceeded(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, -1, -1, false)
	for _, limit := range []int64{20 << 10, 100 << 10, 300 << 10} {
		tt := edgeTester(t, edge, ca, func(c *Config) {
			c.Budget = limit
			c.DLevels = []int{5}
			c.DSecs = 2
			c.Cooldown = 100 * time.Millisecond
			c.Idles = []time.Duration{time.Second}
			c.Life = 2 * time.Second
		})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		tt.ExpA(ctx)
		tt.ExpB(ctx)
		tt.ExpD(ctx)
		cancel()
		if sp := tt.Budget().Spent(); sp > limit {
			t.Errorf("budget %d exceeded: spent %d", limit, sp)
		}
		if tt.Budget().Spent() == 0 {
			t.Errorf("budget %d: nothing was spent", limit)
		}
	}
}

func TestWireNeverPastBudget(t *testing.T) {
	b := NewBudget(1000)
	a, c := net.Pipe()
	defer a.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
		}
	}()
	w := newWire(a, b, 0, false)
	if _, err := w.Write(make([]byte, 5000)); err != ErrBudget {
		t.Fatalf("write err %v", err)
	}
	if b.Spent() != 1000 || w.up.Load() != 1000 {
		t.Errorf("spent %d, written %d", b.Spent(), w.up.Load())
	}
}
