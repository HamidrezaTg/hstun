package mobile

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"hstun/internal/client"
)

// latencyTries and latencyTimeout bound one Latency call: a few TLS handshakes, each limited, so a dead exit answers
// in a few seconds instead of hanging a list of profiles.
const (
	latencyTries   = 3
	latencyTimeout = 4 * time.Second
	latencyBudget  = 15 * time.Second
)

// Latency measures how fast the profile's exit answers from this device, without a running tunnel: TLS handshakes
// (dial plus handshake, with the carriers' SNI and fingerprint) to the profile's edge addresses ("connect") or, when
// there are none, to the server name. It returns JSON {"ms": median of the good tries (best address), "addr",
// "ok", "tries", "loss": 0..1, "error"}; "ms" is 0 and "error" set when nothing answered. It changes nothing and
// sends no tunnel traffic, so it is safe to run for many profiles in parallel (the app limits how many).
func Latency(profileJSON string, prot Protector) string {
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		return errJSON(err)
	}
	targets := append([]string(nil), cfg.Client.Connect...)
	if len(targets) > 4 {
		targets = targets[:4]
	}
	if len(targets) == 0 {
		targets = []string{cfg.Client.Server}
	}
	for i, t := range targets {
		if _, _, err := net.SplitHostPort(t); err != nil {
			targets[i] = net.JoinHostPort(t, "443")
		}
	}
	control, resolver := dialHooks(p, prot)
	ctx, cancel := context.WithTimeout(context.Background(), latencyBudget)
	defer cancel()
	res, err := client.ScanEdgesDial(ctx, cfg, targets, latencyTries, latencyTimeout, control, resolver)
	if len(res) == 0 {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return errJSON(err)
	}
	best := res[0] // ScanEdgesDial ranks: least loss first, then the lowest median
	out := map[string]any{"addr": best.Addr, "ok": best.OK, "tries": best.Tries, "loss": best.Loss, "ms": best.Median}
	if best.OK == 0 {
		out["ms"] = 0.0
		out["error"] = orStr(best.Err, "no answer")
	}
	b, _ := json.Marshal(out)
	return string(b)
}
