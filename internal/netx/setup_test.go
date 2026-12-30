package netx

import (
	"bytes"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// recConn records the writes that reach it.
type recConn struct {
	net.Conn
	mu     sync.Mutex
	writes [][]byte
	fail   error
}

func (r *recConn) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return 0, r.fail
	}
	r.writes = append(r.writes, append([]byte(nil), p...))
	return len(p), nil
}
func (r *recConn) Close() error { return nil }
func (r *recConn) got() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte(nil), r.writes...)
}

func TestSetupCoalesceMergesSmallWrites(t *testing.T) {
	rc := &recConn{}
	c := SetupCoalesce(rc, 20*time.Millisecond, 24)
	hello := bytes.Repeat([]byte{1}, 1900)
	_, _ = c.Write(hello) // the first write goes at once
	if n := len(rc.got()); n != 1 {
		t.Fatalf("the first write was held: %d writes", n)
	}
	for _, sz := range []int{64, 534, 177, 63, 58} { // the setup of a session, back to back
		_, _ = c.Write(bytes.Repeat([]byte{2}, sz))
	}
	if n := len(rc.got()); n != 1 {
		t.Fatalf("small writes left at once: %d writes", n)
	}
	time.Sleep(60 * time.Millisecond)
	w := rc.got()
	if len(w) != 2 || len(w[1]) != 64+534+177+63+58 {
		t.Fatalf("want the five small writes in one, got %d writes %v", len(w), sizes(w))
	}
}

func TestSetupCoalesceBoundsTheDelay(t *testing.T) {
	rc := &recConn{}
	c := SetupCoalesce(rc, 10*time.Millisecond, 24)
	_, _ = c.Write([]byte("hello"))
	t0 := time.Now()
	_, _ = c.Write([]byte("x"))
	deadline := time.After(500 * time.Millisecond)
	for len(rc.got()) < 2 {
		select {
		case <-deadline:
			t.Fatal("a held write never left")
		case <-time.After(time.Millisecond):
		}
	}
	if d := time.Since(t0); d > 100*time.Millisecond {
		t.Fatalf("a write waited %v with a 10 ms hold", d)
	}
}

func TestSetupCoalesceNeverBuildsMoreThanOneSegmentAndKeepsOrder(t *testing.T) {
	rc := &recConn{}
	c := SetupCoalesce(rc, time.Second, 24)
	_, _ = c.Write([]byte("hello"))
	var want []byte
	for i := 0; i < 5; i++ {
		p := bytes.Repeat([]byte{byte('a' + i)}, 400)
		want = append(want, p...)
		_, _ = c.Write(p)
	}
	// 400-byte writes: three fit in one segment (1200); the fourth would make 1600, so the 1200 go at once
	if w := rc.got(); len(w) != 2 || len(w[1]) != 1200 {
		t.Fatalf("a merged write grew past one segment: %v", sizes(w))
	}
	big := bytes.Repeat([]byte{'z'}, 3000)
	want = append(want, big...)
	_, _ = c.Write(big) // a write of its own goes out after what is held, in order
	_ = c.Close()       // nothing is left held
	var all []byte
	for _, x := range rc.got()[1:] {
		all = append(all, x...)
	}
	if !bytes.Equal(all, want) {
		t.Fatal("the bytes changed or came out of order")
	}
	for _, n := range sizes(rc.got()[1:]) {
		if n > setupFlush && n != 800+3000 && n != 3000 {
			t.Fatalf("unexpected write size %d in %v", n, sizes(rc.got()))
		}
	}
}

func TestSetupCoalescePassesThroughAfterNWrites(t *testing.T) {
	rc := &recConn{}
	c := SetupCoalesce(rc, time.Second, 3) // the hello, then two held writes, then pass-through
	_, _ = c.Write([]byte("hello"))
	_, _ = c.Write([]byte("a"))
	_, _ = c.Write([]byte("b")) // the last looked-at write flushes what is held
	if w := rc.got(); len(w) != 2 || string(w[1]) != "ab" {
		t.Fatalf("got %v", sizes(w))
	}
	_, _ = c.Write([]byte("c"))
	_, _ = c.Write([]byte("d"))
	if w := rc.got(); len(w) != 4 {
		t.Fatalf("writes after the setup must not be held: %v", sizes(w))
	}
}

func TestSetupCoalesceReportsAFailedFlushAndOffIsTransparent(t *testing.T) {
	rc := &recConn{}
	c := SetupCoalesce(rc, 5*time.Millisecond, 24)
	_, _ = c.Write([]byte("hello"))
	rc.mu.Lock()
	rc.fail = errors.New("broken")
	rc.mu.Unlock()
	_, _ = c.Write([]byte("x"))
	time.Sleep(50 * time.Millisecond)
	if _, err := c.Write([]byte("y")); err == nil {
		t.Fatal("a failed flush was not reported")
	}
	if SetupCoalesce(rc, 0, 24) != net.Conn(rc) || SetupCoalesce(rc, time.Millisecond, 0) != net.Conn(rc) {
		t.Fatal("with a zero hold or count the conn must be returned as it is")
	}
}

func sizes(w [][]byte) []int {
	var out []int
	for _, x := range w {
		out = append(out, len(x))
	}
	return out
}
