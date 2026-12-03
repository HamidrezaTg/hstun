package cfedge

import (
	"context"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/client"
)

func TestRangesAreTheCloudflareList(t *testing.T) {
	if !strings.Contains(rangesTxt, "https://www.cloudflare.com/ips-v4") {
		t.Fatal("the list must say where it comes from")
	}
	rs := Ranges()
	if len(rs) < 10 {
		t.Fatalf("%d ranges", len(rs))
	}
	for _, ip := range []string{"104.16.0.1", "172.67.5.5", "188.114.97.7", "162.159.1.1"} {
		if !Contains(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be Cloudflare", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "46.0.0.1", "::1", "104.15.255.255"} {
		if Contains(netip.MustParseAddr(ip)) {
			t.Errorf("%s should not be Cloudflare", ip)
		}
	}
}

func TestDrawGivesDistinctCloudflareAddresses(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	got := Draw(r, 100, map[string]bool{"104.16.0.5": true})
	if len(got) != 100 {
		t.Fatalf("drew %d", len(got))
	}
	seen := map[string]bool{}
	for _, s := range got {
		a := netip.MustParseAddr(s)
		if !Contains(a) {
			t.Errorf("%s is not in a Cloudflare range", s)
		}
		if b := a.As4()[3]; b == 0 || b == 255 {
			t.Errorf("%s is a network or broadcast address", s)
		}
		if seen[s] || s == "104.16.0.5" {
			t.Errorf("%s repeated or excluded", s)
		}
		seen[s] = true
	}
	// the same seed draws the same addresses; another seed draws others
	again := Draw(rand.New(rand.NewPCG(1, 2)), 100, map[string]bool{"104.16.0.5": true})
	other := Draw(rand.New(rand.NewPCG(3, 4)), 100, nil)
	same, diff := true, false
	for i := range got {
		same = same && got[i] == again[i]
		diff = diff || got[i] != other[i]
	}
	if !same || !diff {
		t.Fatal("drawing is not deterministic for a seed or ignores it")
	}
	// the draw spreads over the ranges: not all in one /13
	blocks := map[string]bool{}
	for _, s := range got {
		blocks[strings.Join(strings.Split(s, ".")[:1], ".")] = true
	}
	if len(blocks) < 4 {
		t.Fatalf("addresses cluster in %d first octets", len(blocks))
	}
}

// fake scanner: addresses ending in an even last octet answer, the lower the octet the faster; "bad:" ones never answer.
type fake struct {
	calls    atomic.Int64
	attempts atomic.Int64
	seen     []string
}

func (f *fake) scan(ctx context.Context, addrs []string, tries int, _ time.Duration) ([]client.EdgeResult, error) {
	f.calls.Add(1)
	f.attempts.Add(int64(len(addrs) * tries))
	f.seen = append(f.seen, addrs...)
	var out []client.EdgeResult
	for _, a := range addrs {
		h, _, _ := net.SplitHostPort(a)
		last := int(netip.MustParseAddr(h).As4()[3])
		r := client.EdgeResult{Addr: a, Tries: tries}
		if last%2 == 0 {
			r.OK, r.Median = tries, float64(last)
		} else {
			r.Err = "timeout"
			r.Loss = 1
		}
		out = append(out, r)
	}
	// rank like ScanEdgesDial: answered first, lowest median first
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if (out[j].OK > 0 && out[i].OK == 0) || (out[j].OK > 0 && out[i].OK > 0 && out[j].Median < out[i].Median) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func TestRunKeepsTheBestFiveOfOwnStoredAndDrawn(t *testing.T) {
	f := &fake{}
	o := Options{Random: 100, Rand: rand.New(rand.NewPCG(7, 7))}
	res, err := Run(context.Background(), f.scan, []string{"104.16.0.2", "104.16.0.3:443"}, []string{"104.16.0.4:443", "104.16.0.2"}, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Best) != 5 {
		t.Fatalf("best = %v", res.Best)
	}
	// ranked best first: every kept address answers, in non-decreasing last octet (the fake's time)
	prev := -1
	for _, a := range res.Best {
		h, port, _ := net.SplitHostPort(a)
		last := int(netip.MustParseAddr(h).As4()[3])
		if port != "443" || last%2 != 0 || last < prev {
			t.Errorf("bad best list %v", res.Best)
		}
		prev = last
	}
	// the own and stored addresses were part of the first pass (once each), and the odd one that cannot answer is not kept
	count := map[string]int{}
	for _, a := range f.seen {
		count[a]++
	}
	if count["104.16.0.2:443"] < 1 || count["104.16.0.3:443"] != 1 || count["104.16.0.4:443"] < 1 {
		t.Errorf("known addresses not scanned as expected: %v", count)
	}
	if res.Drawn != 100 || f.calls.Load() != 2 {
		t.Errorf("drawn %d, calls %d", res.Drawn, f.calls.Load())
	}
}

func TestRunStaysInTheBudget(t *testing.T) {
	f := &fake{}
	// 1 MB at 6 KB a handshake: about 170 attempts in all, the refinement included
	res, err := Run(context.Background(), f.scan, []string{"104.16.0.2"}, nil, Options{Random: 5000, Rand: rand.New(rand.NewPCG(1, 1))})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes > 1<<20 || f.attempts.Load() > (1<<20)/(6<<10) {
		t.Fatalf("%d bytes, %d attempts", res.Bytes, f.attempts.Load())
	}
	if res.Drawn < 100 || res.Drawn > 170 {
		t.Fatalf("drew %d", res.Drawn)
	}
	// a tighter budget draws fewer
	g := &fake{}
	small, _ := Run(context.Background(), g.scan, nil, nil, Options{Random: 5000, BudgetBytes: 200 << 10, Rand: rand.New(rand.NewPCG(1, 1))})
	if small.Drawn >= res.Drawn || small.Bytes > 200<<10 {
		t.Fatalf("small budget: drew %d, %d bytes", small.Drawn, small.Bytes)
	}
}

func TestRankOnlyDoesNotDiscover(t *testing.T) {
	f := &fake{}
	res, err := Run(context.Background(), f.scan, []string{"104.16.0.2", "104.16.0.8"}, []string{"104.16.0.6:443"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Drawn != 0 {
		t.Fatalf("drew %d", res.Drawn)
	}
	for _, a := range f.seen {
		if !strings.HasPrefix(a, "104.16.0.") {
			t.Fatalf("scanned %s", a)
		}
	}
	if len(res.Best) != 3 || res.Best[0] != "104.16.0.2:443" {
		t.Fatalf("best %v", res.Best)
	}
	if _, err := Run(context.Background(), f.scan, nil, nil, Options{}); err == nil {
		t.Fatal("nothing to scan must be an error")
	}
}

func TestRunStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	scan := func(ctx context.Context, addrs []string, tries int, _ time.Duration) ([]client.EdgeResult, error) {
		return nil, ctx.Err()
	}
	if _, err := Run(ctx, scan, []string{"104.16.0.2"}, nil, Options{Random: 10}); err == nil {
		t.Fatal("a cancelled scan must say so")
	}
}
