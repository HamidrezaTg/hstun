package paths

import (
	"slices"
	"time"
)

// FreshFor is how long a speed result is reused.
const FreshFor = 48 * time.Hour

// Speed is a path's bandwidth from this host (Mbit/s), when it was measured (unix ms) or an error.
type Speed struct {
	Down float64 `json:"down"`
	Up   float64 `json:"up"`
	Ms   int     `json:"ms"`
	At   int64   `json:"at"`
	Err  string  `json:"-"`
}

// OK is a real measurement: no error and some download speed.
func (s Speed) OK() bool { return s.Err == "" && s.Down > 0 }

// Fresh is true when s is a measurement made at most FreshFor before nowMs.
func (s Speed) Fresh(nowMs int64) bool {
	d := nowMs - s.At
	return s.OK() && d >= -60_000 && d <= FreshFor.Milliseconds()
}

// SpeedCandidates are the paths a speed test measures: the n with the lowest ping among those that answered, minus the ones with a
// fresh result (unless force). Paths whose ping failed or was not made are never tested.
func SpeedCandidates(ps []Path, ping map[string]Ping, speeds map[string]Speed, n int, nowMs int64, force bool) []Path {
	var ok []Path
	for _, p := range ps {
		if pg, has := ping[p.ID]; has && pg.OK {
			ok = append(ok, p)
		}
	}
	slices.SortStableFunc(ok, func(a, b Path) int { return cmpInt(ping[a.ID].Ms, ping[b.ID].Ms) })
	if n < 0 {
		n = 0
	}
	if len(ok) > n {
		ok = ok[:n]
	}
	if force {
		return ok
	}
	var out []Path
	for _, p := range ok {
		if s, has := speeds[p.ID]; !has || !s.Fresh(nowMs) {
			out = append(out, p)
		}
	}
	return out
}
