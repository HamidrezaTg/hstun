// Package cfprobe measures how a path (Iranian DPI in front of Cloudflare) cuts
// or throttles connections to a Cloudflare-fronted hstun exit. The exit side is
// internal/cfprobe/responder. Every experiment returns structured results; the
// whole run obeys a byte budget and a time budget.
package cfprobe

import (
	"errors"
	"net"
	"sync/atomic"
	"time"
)

// ErrBudget is returned by connections when the run's byte budget is used up.
var ErrBudget = errors.New("cfprobe: byte budget exhausted")

// Budget counts every byte that crosses a probe connection (TLS handshakes
// included, in both directions) and refuses to go past its limit: reads are
// shortened and writes cut at the limit, so the cap is exact, not approximate.
type Budget struct {
	limit int64
	spent atomic.Int64
}

// NewBudget makes a budget of limit bytes.
func NewBudget(limit int64) *Budget { return &Budget{limit: limit} }

// Spent is the number of bytes used.
func (b *Budget) Spent() int64 { return b.spent.Load() }

// Limit is the total.
func (b *Budget) Limit() int64 { return b.limit }

// Remaining is what is left.
func (b *Budget) Remaining() int64 { return max(0, b.limit-b.spent.Load()) }

// take reserves up to n bytes and returns how many it got.
func (b *Budget) take(n int64) int64 {
	for {
		s := b.spent.Load()
		got := min(n, max(0, b.limit-s))
		if got == 0 || b.spent.CompareAndSwap(s, s+got) {
			return got
		}
	}
}

func (b *Budget) refund(n int64) {
	if n > 0 {
		b.spent.Add(-n)
	}
}

// wire sits between TCP and TLS: it counts and budgets the bytes the path sees,
// and can split writes into small TCP segments.
type wire struct {
	net.Conn
	b        *Budget
	up, down atomic.Int64
	last     atomic.Int64 // unix nanos of the last byte in either direction
	seg      int          // when > 0, writes go out in pieces of this size
}

func newWire(c net.Conn, b *Budget, seg int, nagle bool) *wire {
	w := &wire{Conn: c, b: b, seg: seg}
	w.last.Store(time.Now().UnixNano())
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(!nagle)
	}
	return w
}

func (w *wire) touch() { w.last.Store(time.Now().UnixNano()) }

func (w *wire) idle() time.Duration { return time.Since(time.Unix(0, w.last.Load())) }

func (w *wire) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	got := w.b.take(int64(len(p)))
	if got == 0 {
		_ = w.Conn.Close()
		return 0, ErrBudget
	}
	n, err := w.Conn.Read(p[:got])
	w.b.refund(got - int64(n))
	if n > 0 {
		w.down.Add(int64(n))
		w.touch()
	}
	return n, err
}

func (w *wire) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		piece := p
		if w.seg > 0 && len(piece) > w.seg {
			piece = piece[:w.seg]
		}
		got := w.b.take(int64(len(piece)))
		if got == 0 {
			_ = w.Conn.Close()
			return total, ErrBudget
		}
		n, err := w.Conn.Write(piece[:got])
		w.b.refund(got - int64(n))
		if n > 0 {
			w.up.Add(int64(n))
			w.touch()
		}
		total += n
		if err != nil {
			return total, err
		}
		if int64(n) < int64(len(piece)) {
			_ = w.Conn.Close()
			return total, ErrBudget
		}
		p = p[len(piece):]
	}
	return total, nil
}

// int64Counter is an atomic counter.
type int64Counter struct{ v atomic.Int64 }

func (c *int64Counter) Add(n int64) { c.v.Add(n) }
func (c *int64Counter) Load() int64 { return c.v.Load() }
