package entry

import (
	"net/netip"
	"testing"
	"time"

	"hstun/internal/proto"
)

func dest(s string) proto.UDPDest {
	ap := netip.MustParseAddrPort(s)
	return proto.UDPDest{IP: ap.Addr(), Port: ap.Port()}
}

func TestRealtimePorts(t *testing.T) {
	r := newRealtimeRule()
	for s, want := range map[string]bool{
		"1.2.3.4:3478": true, "1.2.3.4:3481": true, "1.2.3.4:19302": true, "1.2.3.4:19309": true,
		"1.2.3.4:8801": true, "1.2.3.4:597": true, "1.2.3.4:1400": true, "1.2.3.4:5349": true,
		"1.2.3.4:53": false, "1.2.3.4:443": false, "1.2.3.4:5000": false, "1.2.3.4:19310": false,
		"1.2.3.4:3477": false, "1.2.3.4:123": false,
	} {
		if got := r.Is(dest(s)); got != want {
			t.Errorf("%s: realtime %v, want %v", s, got, want)
		}
	}
}

// fakeClock drives the rule's time.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }

// TestRealtimeLearned: 50 small datagrams a second teach the destination (the
// next association to it is realtime); bulk-sized ones, a slow rate, a start after
// the first 5 s, DNS and QUIC teach nothing; the lesson expires after 10 minutes.
func TestRealtimeLearned(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1e9, 0)}
	r := newRealtimeRule()
	r.now = clk.now
	send := func(d proto.UDPDest, flags byte, pps, size int, dur, delay time.Duration) bool {
		learned := false
		w := r.watch(d, flags, func() { learned = true })
		if w == nil {
			return false
		}
		clk.add(delay)
		for i := 0; i < int(dur.Seconds()*float64(pps)); i++ {
			w(size)
			clk.add(time.Second / time.Duration(pps))
		}
		return learned
	}
	voice := dest("5.6.7.8:40000")
	if r.Is(voice) {
		t.Fatal("unknown port realtime before learning")
	}
	if !send(voice, 0, 50, 160, 2*time.Second, 0) || !r.Is(voice) {
		t.Fatal("50 pps of 160 bytes did not teach the destination")
	}
	if send(dest("5.6.7.8:40001"), 0, 50, 1200, 3*time.Second, 0) {
		t.Fatal("1200-byte datagrams taught it (a video or bulk flow)")
	}
	if send(dest("5.6.7.8:40002"), 0, 10, 100, 3*time.Second, 0) {
		t.Fatal("10 pps taught it")
	}
	if send(dest("5.6.7.8:40003"), 0, 50, 100, 2*time.Second, 6*time.Second) {
		t.Fatal("a flow that starts after the watch taught it")
	}
	if send(dest("5.6.7.8:53"), 0, 50, 100, 2*time.Second, 0) || send(dest("5.6.7.8:443"), 0, 50, 100, 2*time.Second, 0) {
		t.Fatal("DNS or QUIC taught it")
	}
	if send(dest("5.6.7.8:40004"), proto.UDPFlagDNS, 50, 100, 2*time.Second, 0) {
		t.Fatal("a DNS-flagged association taught it")
	}
	clk.add(realtimeLearnFor + time.Second)
	if r.Is(voice) {
		t.Fatal("the lesson did not expire")
	}
	for i := 0; i < realtimeLearnMax+50; i++ {
		r.learn(proto.UDPDest{IP: netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}), Port: 9})
	}
	if n := r.Learned(); n > realtimeLearnMax {
		t.Fatalf("learned %d destinations, cap %d", n, realtimeLearnMax)
	}
}
