package mux

import (
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// CoalesceWindow is how long the realtime session holds a write so that what else
// becomes ready in that time (the body behind a yamux header, datagrams of other
// calls) goes out in the same record. No byte waits longer than this.
const CoalesceWindow = 3 * time.Millisecond

// coalesceMax flushes at once when this much is waiting.
const coalesceMax = 16 << 10

// Coalescer sits between a yamux session and its carrier conn. With a window of
// 0 every Write goes straight through (as without it); with a window, the first
// Write after a flush starts a timer and every Write until it fires is appended,
// then all of it is written to the conn in one Write (one sealed record, one
// carrier message). yamux writes from one goroutine, so holding a write for the
// window delays nothing else; padding rides on the merged record (seal adds it in
// the same Write), so it only fills and never waits.
//
// A failed flush closes the conn, which ends the session (the reader fails), and
// every later Write returns the error.
type Coalescer struct {
	net.Conn
	window atomic.Int64 // nanoseconds; 0 = pass through

	mu      sync.Mutex
	buf     []byte
	timer   *time.Timer
	pending bool
	err     error

	writes  atomic.Int64 // Write calls from above
	flushes atomic.Int64 // Writes to the conn below (records)
}

// NewCoalescer wraps c; window 0 passes writes straight through until SetWindow.
func NewCoalescer(c net.Conn, window time.Duration) *Coalescer {
	k := &Coalescer{Conn: c}
	k.window.Store(int64(window))
	return k
}

// SetWindow changes the window (0 turns coalescing off; what waits is sent at once).
func (k *Coalescer) SetWindow(d time.Duration) {
	k.window.Store(int64(d))
	if d == 0 {
		k.mu.Lock()
		if k.pending {
			_ = k.flushLocked()
		}
		k.mu.Unlock()
	}
}

// Window is the current window.
func (k *Coalescer) Window() time.Duration { return time.Duration(k.window.Load()) }

// Counts returns the writes it took and the writes it made.
func (k *Coalescer) Counts() (writes, records int64) { return k.writes.Load(), k.flushes.Load() }

func (k *Coalescer) Write(p []byte) (int, error) {
	w := time.Duration(k.window.Load())
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return 0, k.err
	}
	k.writes.Add(1)
	if w <= 0 && !k.pending {
		k.flushes.Add(1)
		n, err := k.Conn.Write(p)
		if err != nil {
			k.err = err
		}
		return n, err
	}
	k.buf = append(k.buf, p...)
	if len(k.buf) >= coalesceMax || w <= 0 {
		if err := k.flushLocked(); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	if !k.pending {
		k.pending = true
		if k.timer == nil {
			k.timer = time.AfterFunc(w, k.onTimer)
		} else {
			k.timer.Reset(w)
		}
	}
	return len(p), nil
}

func (k *Coalescer) onTimer() {
	k.mu.Lock()
	if k.pending {
		_ = k.flushLocked()
	}
	k.mu.Unlock()
}

// flushLocked writes what waits; the caller holds mu.
func (k *Coalescer) flushLocked() error {
	if k.timer != nil {
		k.timer.Stop()
	}
	k.pending = false
	if len(k.buf) == 0 || k.err != nil {
		k.buf = k.buf[:0]
		return k.err
	}
	k.flushes.Add(1)
	_, err := k.Conn.Write(k.buf)
	if cap(k.buf) > 4*coalesceMax {
		k.buf = nil
	} else {
		k.buf = k.buf[:0]
	}
	if err != nil {
		k.err = err
		_ = k.Conn.Close()
	}
	return err
}

// WritePad sends a padding frame (keepalive) after what waits, if the conn below
// can send padding.
func (k *Coalescer) WritePad(n int) error {
	pw, ok := k.Conn.(padWriter)
	if !ok {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.flushLocked(); err != nil {
		return err
	}
	return pw.WritePad(n)
}

// QueuePad passes the request on: the padding rides on the next record, whatever
// it is (the coalescer flushes it, a keepalive ping, within the window).
func (k *Coalescer) QueuePad(n int) {
	if pq, ok := k.Conn.(padQueuer); ok {
		pq.QueuePad(n)
	}
}

// Close closes the conn at once (without taking the lock, so a flush blocked on a
// stalled peer cannot hold it up); what was still waiting, at most one window's
// worth, is lost with the session.
func (k *Coalescer) Close() error { return k.Conn.Close() }
