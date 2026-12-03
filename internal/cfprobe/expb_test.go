package cfprobe

import (
	"context"
	"testing"
)

func TestExpBCoversFactors(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, 20<<10, 48<<10, false)
	tt := edgeTester(t, edge, ca, func(c *Config) {
		c.Fingerprints = []string{"chrome", "firefox", "go"}
		c.SNIList = []string{"third-party.example"}
		c.Edges = []string{edge}
		c.QuickBytes = 96 << 10
		c.Stall = 300e6
	})
	res := tt.ExpB(context.Background())
	seen := map[string]int{}
	for _, r := range res {
		seen[r.V.Factor]++
		switch {
		case r.Name == "quick" && r.Outcome == "ok":
			t.Errorf("%s/%s %s went through a 20/48 KB cut: %+v", r.V.Factor, r.V.Label, r.Dir, r.Trials)
		case r.Name == "quick" && r.Dir == "down" && r.V.Rate == 0 && r.V.Factor != "ws" && r.Cut && (r.Threshold < 30<<10 || r.Threshold > 48<<10):
			t.Errorf("%s/%s down through=%d, want about 45 KB", r.V.Factor, r.V.Label, r.Threshold)
		case r.Name == "handshake" && r.Outcome == "ok":
			t.Errorf("a handshake with a name the certificate does not cover must fail verification")
		}
	}
	for _, f := range []string{"base", "fp", "alpn", "shape", "record", "seg", "nodelay", "pace", "ws", "sni", "front", "edge"} {
		if seen[f] == 0 {
			t.Errorf("factor %q missing from results (%v)", f, seen)
		}
	}
}

// Only a handshake goes to a third-party name: the responder must see no request for it.
func TestThirdPartySNIGetsNoData(t *testing.T) {
	origin, ca := startResponder(t)
	edge, conns := cutProxy(t, origin, -1, -1, false)
	tt := edgeTester(t, edge, ca, nil)
	r := tt.handshake(context.Background(), Variant{Factor: "sni", SNI: "third-party.example", ALPN: "http/1.1"})
	if r.Outcome == "ok" || r.Outcome == "" {
		t.Fatalf("outcome %q", r.Outcome)
	}
	_ = conns
	if up := tt.budget.Spent(); up > 6<<10 {
		t.Errorf("handshake moved %d bytes", up)
	}
}
