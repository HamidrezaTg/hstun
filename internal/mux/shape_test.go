package mux

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"hstun/internal/seal"
)

// recConn records the size of every write on the carrier (one write = one record).
type recConn struct {
	net.Conn
	mu    sync.Mutex
	sizes []int
}

func (r *recConn) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.sizes = append(r.sizes, len(p))
	r.mu.Unlock()
	return r.Conn.Write(p)
}

func (r *recConn) take() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sizes
	r.sizes = nil
	return s
}

// A TLS 1.3 handshake and a first request/response as an inner client and
// server write them: ClientHello with a post-quantum key share, the server's
// flight, Finished, two session tickets, a request, a response.
var (
	innerClient = []int{1906, 80, 420}
	innerServer = []int{2600, 250, 250, 1300}
)

// shapedRun sends the inner pattern through one stream of a sealed yamux session
// and returns the record sizes each side wrote while it did, and the padding sent.
func shapedRun(t *testing.T, vpad bool) (client, server []int, padded int64) {
	t.Helper()
	a, b := net.Pipe()
	ra, rb := &recConn{Conn: a}, &recConn{Conn: b}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sa, _ := seal.Wrap(ra, key, true)
	sb, _ := seal.Wrap(rb, key, false)
	for _, s := range []seal.Conn{sa, sb} {
		s.SetPadding(seal.PadOff) // only the stream padding is under test
		s.SetPeerPadding(true)
	}
	sha, shb := NewShaper(sa), NewShaper(sb)
	sha.SetActive(vpad)
	shb.SetActive(vpad)
	da, err := Dialer(sha, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer da.Close()
	lb, err := Listener(shb, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lb.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		st, err := lb.AcceptStream()
		if err == nil {
			accepted <- st
		}
	}()
	cs, err := da.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	time.Sleep(20 * time.Millisecond)
	ra.take()
	rb.take()
	var ss net.Conn
	send := func(w, r net.Conn, n int) {
		msg := make([]byte, n)
		_, _ = rand.Read(msg)
		errc := make(chan error, 1)
		go func() { _, err := w.Write(msg); errc <- err }()
		got := make([]byte, n)
		if r == nil {
			select {
			case ss = <-accepted:
			case <-time.After(3 * time.Second):
				t.Fatal("no stream")
			}
			r = ss
		}
		if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, msg) {
			t.Fatalf("data through the shaped stream: %v", err)
		}
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	send(cs, nil, innerClient[0])
	send(ss, cs, innerServer[0])
	send(cs, ss, innerClient[1])
	send(ss, cs, innerServer[1])
	send(ss, cs, innerServer[2])
	send(cs, ss, innerClient[2])
	send(ss, cs, innerServer[3])
	time.Sleep(20 * time.Millisecond)
	return ra.take(), rb.take(), sha.Padded() + shb.Padded()
}

// Without stream padding every inner record shows up as a carrier record of its
// own size plus a constant; with it, none of those sizes appears, the small ones
// (Finished, tickets, the request) are as large as the ClientHello band, and the
// padding stays within its budget. Data arrives intact either way.
func TestShaperHidesTLSHandshakeRecordSizes(t *testing.T) {
	plainC, plainS, _ := shapedRun(t, false)
	shapedC, shapedS, padded := shapedRun(t, true)
	msg := fmt.Sprintf("carrier records, client side: plain %v shaped %v; server side: plain %v shaped %v; padding %d bytes",
		plainC, shapedC, plainS, shapedS, padded)
	t.Log(msg)
	fmt.Println(msg)
	// A body record without shaping: yamux sends the frame header and the body in one
	// write, so the record is the frame header plus the body plus the seal overhead.
	inner := func(n int) int { return n + yamuxHdr + seal.FrameOverhead }
	plainSet := map[int]bool{}
	for _, n := range append(append([]int{}, innerClient...), innerServer...) {
		plainSet[inner(n)] = true
	}
	for _, n := range plainC {
		if n > 100 && !plainSet[n] {
			t.Fatalf("the unshaped run should show the inner sizes, got %v", plainC)
		}
	}
	// One record per inner write, and never the inner record's own size.
	for _, side := range []struct {
		shaped, inner []int
	}{{shapedC, innerClient}, {shapedS, innerServer}} {
		if len(side.shaped) != len(side.inner) {
			t.Fatalf("records %v for inner writes %v: want one each", side.shaped, side.inner)
		}
		for i, n := range side.shaped {
			if n == inner(side.inner[i]) || n == inner(side.inner[i])+yamuxHdr {
				t.Errorf("record of %d bytes for an inner write of %d: the size shows through", n, side.inner[i])
			}
		}
	}
	// The handshake records (ClientHello and Finished; the server's flight and its two
	// tickets) all fall in or above the band; later ones get what is left of the budget.
	for i, n := range shapedC[:min(2, len(shapedC))] {
		if n < vpadLow {
			t.Errorf("client handshake record %d: %d bytes, below the band", i, n)
		}
	}
	for i, n := range shapedS[:min(3, len(shapedS))] {
		if n < vpadLow {
			t.Errorf("server handshake record %d: %d bytes, below the band", i, n)
		}
	}
	if padded > 2*(vpadBudget+VPadWrites*(sealOverhead+vpadJitter)) || padded == 0 {
		t.Errorf("padding %d bytes, want 1..%d per stream", padded, 2*(vpadBudget+VPadWrites*(sealOverhead+vpadJitter)))
	}
}

// After VPadWrites data frames a stream is no longer shaped; a frame of bulk
// size is never held; the shaper is transparent when not active.
func TestShaperLimits(t *testing.T) {
	sh := NewShaper(nil)
	hdr := func(typ byte, flags uint16, id uint32, n int) []byte {
		b := make([]byte, 12)
		b[1] = typ
		b[2], b[3] = byte(flags>>8), byte(flags)
		b[4], b[5], b[6], b[7] = byte(id>>24), byte(id>>16), byte(id>>8), byte(id)
		b[8], b[9], b[10], b[11] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
		return b
	}
	sh.scan(hdr(1, flagSYN, 3, 0))
	for i := 0; i < VPadWrites; i++ {
		first, open := sh.scan(hdr(yamuxData, 0, 3, 100))
		if first == nil || !open {
			t.Fatalf("frame %d not eligible", i)
		}
		sh.scan(make([]byte, 100))
	}
	if first, _ := sh.scan(hdr(yamuxData, 0, 3, 100)); first != nil {
		t.Fatal("frame after VPadWrites still shaped")
	}
	sh.scan(make([]byte, 100))
	sh.scan(hdr(1, flagACK, 4, 0))
	if first, open := sh.scan(hdr(yamuxData, 0, 4, vpadMaxFrame+1)); first != nil || open {
		t.Fatal("a bulk frame is held")
	}
}
