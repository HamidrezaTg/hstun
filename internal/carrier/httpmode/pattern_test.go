package httpmode

import (
	"context"
	"net"
	"testing"
	"time"

	"hstun/internal/carrier"
)

// A pooled connection carries at most its random request count, then is retired.
func TestPoolRetiresConnectionAtRequestCount(t *testing.T) {
	p := newConnPool(func(context.Context, string, string, func(net.Conn) net.Conn) (net.Conn, error) {
		return nil, context.Canceled
	}, func() (int, int) { return 1 << 20, 1 << 20 })
	p.reqs = carrier.IntRange{Min: 3, Max: 3}
	pc := p.newConn()
	if pc.maxReqs != 3 {
		t.Fatalf("maxReqs %d, want 3", pc.maxReqs)
	}
	pc.dialed.Store(true)
	for i := 0; i < 3; i++ {
		if !pc.usable() {
			t.Fatalf("not usable after %d requests", i)
		}
		pc.reqs.Add(1)
	}
	if pc.usable() {
		t.Fatal("usable after its request count")
	}
	p.release(pc)
	p.mu.Lock()
	n := len(p.idle)
	p.mu.Unlock()
	if n != 0 {
		t.Fatal("a spent connection went back to the idle list")
	}
}

func TestPoolPicksDifferentLifetimes(t *testing.T) {
	p := newConnPool(nil, func() (int, int) { return 1, 1 })
	seen := map[int]bool{}
	ages := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		pc := p.newConn()
		if pc.maxReqs < 8 || pc.maxReqs > 32 || pc.life < 15*time.Second || pc.life > 20*time.Second {
			t.Fatalf("outside the default ranges: %d requests, %v", pc.maxReqs, pc.life)
		}
		seen[pc.maxReqs] = true
		ages[pc.life] = true
	}
	if len(seen) < 10 || len(ages) < 50 {
		t.Fatalf("not random enough: %d request counts, %d lifetimes", len(seen), len(ages))
	}
}
