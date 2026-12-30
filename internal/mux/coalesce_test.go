package mux

import (
	"encoding/binary"
	"io"
	"net"
	"sort"
	"sync"
	"testing"
	"time"
)

// tcpPair is a loopback TCP connection (both ends).
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ch := make(chan net.Conn, 1)
	go func() { c, _ := l.Accept(); ch <- c }()
	a, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b := <-ch
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

// voiceLoad sends flows x pps datagrams of size bytes for d over a yamux session
// whose dialing side writes through a Coalescer with the window, and returns the
// coalescer's counts and the one-way delays (sorted) the receiver saw.
func voiceLoad(t *testing.T, window time.Duration, flows, pps, size int, d time.Duration) (writes, records int64, delays []time.Duration) {
	a, b := tcpPair(t)
	k := NewCoalescer(a, window)
	ds, err := Dialer(k, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	ls, err := Listener(b, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	var mu sync.Mutex
	var wg sync.WaitGroup
	base := time.Now()
	for i := 0; i < flows; i++ {
		st, err := ds.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		in, err := ls.AcceptStream()
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(2)
		go func() { // receiver: each datagram carries the time it was sent
			defer wg.Done()
			buf := make([]byte, size)
			for {
				if _, err := io.ReadFull(in, buf); err != nil {
					return
				}
				sent := time.Duration(binary.BigEndian.Uint64(buf))
				mu.Lock()
				delays = append(delays, time.Since(base)-sent)
				mu.Unlock()
			}
		}()
		go func(i int) { // sender: pps datagrams a second, each flow with its own phase
			defer wg.Done()
			defer st.Close()
			time.Sleep(time.Duration(i) * 7 * time.Millisecond)
			tick := time.NewTicker(time.Second / time.Duration(pps))
			defer tick.Stop()
			end := time.Now().Add(d)
			buf := make([]byte, size)
			for time.Now().Before(end) {
				<-tick.C
				binary.BigEndian.PutUint64(buf, uint64(time.Since(base)))
				if _, err := st.Write(buf); err != nil {
					return
				}
			}
		}(i)
	}
	wg.Wait()
	w, r := k.Counts()
	sort.Slice(delays, func(i, j int) bool { return delays[i] < delays[j] })
	return w, r, delays
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	return d[min(len(d)-1, int(float64(len(d))*p))]
}

// TestCoalescerVoiceLoad: 3 flows at 50 datagrams/s of 160 bytes. Without a window
// every datagram costs one record (yamux sends a frame's header and body in one
// write; before that patch it was two); with the 3 ms window the records per
// datagram drop under one, and the delay added stays within the window (plus
// scheduling slack).
func TestCoalescerVoiceLoad(t *testing.T) {
	const flows, pps, size = 3, 50, 160
	d := 1500 * time.Millisecond
	_, r0, d0 := voiceLoad(t, 0, flows, pps, size, d)
	_, r1, d1 := voiceLoad(t, CoalesceWindow, flows, pps, size, d)
	n0, n1 := float64(len(d0)), float64(len(d1))
	if n0 < float64(flows*pps)*0.9 || n1 < float64(flows*pps)*0.9 {
		t.Fatalf("too few datagrams arrived: %v and %v", n0, n1)
	}
	rpd0, rpd1 := float64(r0)/n0, float64(r1)/n1
	t.Logf("records per datagram: %.2f without coalescing, %.2f with a %v window", rpd0, rpd1, CoalesceWindow)
	t.Logf("delay p50/p99: %v/%v without, %v/%v with", pct(d0, .5), pct(d0, .99), pct(d1, .5), pct(d1, .99))
	if rpd0 < 0.9 || rpd0 > 1.3 {
		t.Fatalf("expected about 1 record per datagram without coalescing, got %.2f", rpd0)
	}
	if rpd1 > 0.9*rpd0 {
		t.Fatalf("coalescing did not cut records: %.2f -> %.2f per datagram", rpd0, rpd1)
	}
	if added := pct(d1, .5) - pct(d0, .5); added > CoalesceWindow+5*time.Millisecond {
		t.Fatalf("median delay grew by %v, more than the window", added)
	}
	if pct(d1, .99) > pct(d0, .99)+CoalesceWindow+20*time.Millisecond {
		t.Fatalf("p99 delay %v with coalescing vs %v without", pct(d1, .99), pct(d0, .99))
	}
}

// TestCoalescerPassThrough: window 0 writes each call straight through.
func TestCoalescerPassThrough(t *testing.T) {
	a, b := tcpPair(t)
	k := NewCoalescer(a, 0)
	for i := 0; i < 5; i++ {
		if _, err := k.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
	}
	if w, r := k.Counts(); w != 5 || r != 5 {
		t.Fatalf("pass through: %d writes, %d records", w, r)
	}
	got := make([]byte, 25)
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(b, got); err != nil {
		t.Fatal(err)
	}
}

// TestCoalescerNeverHoldsLonger: a lone write goes out within the window, and a
// big one at once.
func TestCoalescerNeverHoldsLonger(t *testing.T) {
	a, b := tcpPair(t)
	k := NewCoalescer(a, 20*time.Millisecond)
	t0 := time.Now()
	_, _ = k.Write([]byte("x"))
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	if _, err := io.ReadFull(b, one); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(t0); el < 15*time.Millisecond || el > 500*time.Millisecond {
		t.Fatalf("a lone write arrived after %v (window 20ms)", el)
	}
	big := make([]byte, coalesceMax+10)
	t0 = time.Now()
	_, _ = k.Write(big)
	if _, err := io.ReadFull(b, big); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(t0); el > 15*time.Millisecond {
		t.Fatalf("a big write waited %v", el)
	}
	k.SetWindow(0)
	_, _ = k.Write([]byte("y"))
	if _, r := k.Counts(); r != 3 {
		t.Fatalf("records %d, want 3", r)
	}
}

// TestCoalescerWriteError: a failed flush closes the conn and later writes fail.
func TestCoalescerWriteError(t *testing.T) {
	a, _ := tcpPair(t)
	k := NewCoalescer(a, time.Millisecond)
	_ = a.Close()
	_, _ = k.Write([]byte("x"))
	time.Sleep(20 * time.Millisecond)
	if _, err := k.Write([]byte("y")); err == nil {
		t.Fatal("write after a failed flush succeeded")
	}
}
