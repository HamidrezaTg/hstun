package mobile

import (
	"encoding/json"
	"strings"
)

// Thresholds for "slow": below these the tunnel works but feels bad for browsing.
const (
	slowDownMbit  = 1.0
	slowUpMbit    = 0.3
	slowConnectMs = 3000
	slowPingMs    = 1500
)

// probeSummary is what ProbeSummary returns; the app turns state and hint into its own words.
type probeSummary struct {
	// State is works, slow, unstable (connects, but bigger transfers or idle
	// connections get cut), blocked (no connection at all) or error (the
	// profile or code is wrong; nothing was tried).
	State string `json:"state"`
	// Hint is the one suggestion: none, try_chunk, try_other_network or check_code.
	Hint      string  `json:"hint"`
	Carrier   string  `json:"carrier,omitempty"`
	ConnectMs float64 `json:"connect_ms,omitempty"`
	DownMbit  float64 `json:"down_mbit,omitempty"`
	UpMbit    float64 `json:"up_mbit,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// ProbeSummary turns the JSON of Probe into a short verdict for people, as
// JSON: {"state", "hint", "carrier", "connect_ms", "down_mbit", "up_mbit",
// "error"} (see probeSummary for the values).
func ProbeSummary(probeJSON string) string {
	b, _ := json.Marshal(summarize(probeJSON))
	return string(b)
}

func summarize(probeJSON string) probeSummary {
	var r struct {
		Carrier   string  `json:"carrier"`
		ConnectMs float64 `json:"connect_ms"`
		Connected *bool   `json:"connected"`
		Error     string  `json:"error"`
		SoakP50Ms float64 `json:"soak_p50_ms"`
		DownMbit  float64 `json:"down_mbit"`
		UpMbit    float64 `json:"up_mbit"`
		Verdict   string  `json:"verdict"`
	}
	if err := json.Unmarshal([]byte(probeJSON), &r); err != nil {
		return probeSummary{State: "error", Hint: "check_code", Error: "unreadable test result"}
	}
	s := probeSummary{Carrier: r.Carrier, ConnectMs: r.ConnectMs, DownMbit: r.DownMbit, UpMbit: r.UpMbit, Error: r.Error}
	// another carrier is the first thing to try; chunk (through Cloudflare) is the last resort
	other := "try_chunk"
	if strings.EqualFold(r.Carrier, "chunk") {
		other = "try_other_network"
	}
	switch {
	case r.Connected == nil:
		// Probe could not even build the config: the profile or the code is wrong
		s.State, s.Hint = "error", "check_code"
	case !*r.Connected || r.Verdict == "blocked":
		s.State, s.Hint = "blocked", other
	case r.Verdict == "unstable":
		s.State, s.Hint = "unstable", other
	case (r.DownMbit > 0 && r.DownMbit < slowDownMbit) || (r.UpMbit > 0 && r.UpMbit < slowUpMbit) ||
		r.ConnectMs > slowConnectMs || r.SoakP50Ms > slowPingMs:
		s.State, s.Hint = "slow", "try_other_network"
	default:
		s.State, s.Hint = "works", "none"
	}
	return s
}
