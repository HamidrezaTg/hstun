package cfprobe

import (
	"context"
	"testing"
	"time"
)

func within(got, want, tol int64) bool { return got >= want-tol && got <= want+tol }

// The threshold search finds the configured cut, for both directions, both
// HTTP versions and both ways a path can cut (swallow silently, reset).
func TestSearchFindsConfiguredCut(t *testing.T) {
	const up, down = 20 << 10, 48 << 10
	origin, ca := startResponder(t)
	for _, reset := range []bool{false, true} {
		for _, alpn := range []string{"http/1.1", "h2"} {
			name := map[bool]string{false: "blackhole", true: "reset"}[reset] + "/" + alpn
			if testing.Short() && reset && alpn == "h2" {
				continue
			}
			t.Run(name, func(t *testing.T) {
				edge, _ := cutProxy(t, origin, up, down, reset)
				tt := edgeTester(t, edge, ca, nil)
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				for dir, budget := range map[string]int64{"down": down, "up": up} {
					r := tt.Search(ctx, Variant{Factor: "base", ALPN: alpn}, dir)
					if !r.Cut {
						t.Fatalf("%s: no cut found: %+v", dir, r.Notes)
					}
					if r.ALPN != alpn {
						t.Fatalf("negotiated %q, want %q", r.ALPN, alpn)
					}
					if r.ThresholdWire == 0 || !within(r.ThresholdWire, budget, 4<<10) {
						t.Errorf("%s: wire threshold %d, want %d +-4 KB (body %d, notes %v)", dir, r.ThresholdWire, budget, r.Threshold, r.Notes)
					}
					wantMode := "blackhole"
					if reset {
						wantMode = "reset"
					}
					// a reset may surface as a closed connection on the other side
					if r.Mode != wantMode && !(reset && r.Mode == "closed") {
						t.Errorf("%s: mode %q, want %q", dir, r.Mode, wantMode)
					}
				}
			})
		}
	}
}

func TestSearchNoCut(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, -1, -1, false)
	tt := edgeTester(t, edge, ca, nil)
	for _, dir := range []string{"down", "up"} {
		r := tt.Search(context.Background(), Variant{Factor: "base", ALPN: "http/1.1"}, dir)
		if r.Cut || r.Threshold != tt.cfg.MaxBytes {
			t.Errorf("%s: %+v", dir, r)
		}
	}
}

func TestCumulativeFindsPerConnectionCut(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, 20<<10, 48<<10, false)
	tt := edgeTester(t, edge, ca, nil)
	for _, alpn := range []string{"http/1.1", "h2"} {
		for dir, budget := range map[string]int64{"down": 48 << 10, "up": 20 << 10} {
			r := tt.cumulative(context.Background(), Variant{ALPN: alpn}, dir, 4<<10, 200<<10)
			if !r.Cut || r.Threshold > budget || r.Threshold < budget-10<<10 {
				t.Errorf("%s %s: cumulative %+v (budget %d)", alpn, dir, r, budget)
			}
		}
	}
}
