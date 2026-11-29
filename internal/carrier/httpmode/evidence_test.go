package httpmode

import (
	"testing"
	"time"

	"hstun/internal/carrier"
)

func TestEvidenceCause(t *testing.T) {
	cuts := func(e *evidence, d carrier.Dir, n int, gap time.Duration) {
		for i := 0; i < n; i++ {
			e.failed(d, failCut, true)
			time.Sleep(gap)
		}
	}
	quick := func() *evidence { return &evidence{minSpread: 20 * time.Millisecond} }

	// A chunk too big for the path: its retries are cut again and again, a small request passes.
	e := quick()
	cuts(e, carrier.Down, 4, 10*time.Millisecond)
	if got := e.cause(carrier.Down, true); got != carrier.CauseSize {
		t.Fatalf("repeated cuts with a passing probe: %s", got)
	}
	if got := e.cause(carrier.Up, true); got != carrier.CauseUnclear {
		t.Fatalf("the other direction has no evidence: %s", got)
	}
	// The same, but the small probe fails too: the path is down.
	if got := e.cause(carrier.Down, false); got != carrier.CauseConnection {
		t.Fatalf("failed probe: %s", got)
	}
	// Every connection breaking at one moment is a blip, not a size.
	e = quick()
	cuts(e, carrier.Down, 8, 0)
	if got := e.cause(carrier.Down, true); got == carrier.CauseSize {
		t.Fatal("a burst at one instant counted as a size problem")
	}
	// Connection failures (dial, TLS, resets, CDN 5xx) outnumbering the cuts: an outage.
	e = quick()
	cuts(e, carrier.Up, 3, 10*time.Millisecond)
	for i := 0; i < 5; i++ {
		e.failed(carrier.Up, failConn, true)
	}
	if got := e.cause(carrier.Up, true); got != carrier.CauseConnection {
		t.Fatalf("mostly connection failures: %s", got)
	}
	// A full-size request that passed clears the evidence: the size works.
	e = quick()
	cuts(e, carrier.Up, 3, 10*time.Millisecond)
	e.passed(carrier.Up, true)
	cuts(e, carrier.Up, 1, 0)
	if got := e.cause(carrier.Up, true); got == carrier.CauseSize {
		t.Fatal("a full-size request passed after the cuts, yet the size was blamed")
	}
	e.passed(carrier.Up, false) // a smaller one does not clear it
}
