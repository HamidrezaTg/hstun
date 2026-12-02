// Package edgecheck verifies the Cloudflare edge addresses (a path's connect list) that work from the network the host is on. A TLS
// handshake is not proof: some edges pass handshakes and small data but stall on a 5-10 MB download, so an edge counts as good only
// when live traffic or a capped speed test went through it. The rules and the sequence mirror android/shared/.../data/EdgeScan.kt;
// the tests mirror EdgesTest.kt. Results are kept per network because clean addresses differ between ISPs.
package edgecheck

import (
	"context"
	"slices"
	"sync"
	"time"
)

// The constants of the verification.
const (
	// MinDownMbit and MinUpMbit: a speed test through an edge passes when it completes at least this fast, down and up. (The app
	// uses 1 Mbit/s for both; the agent's upload bar is lower because many host links are asymmetric.)
	MinDownMbit = 1.0
	MinUpMbit   = 0.25
	// LiveBytes at an average of LiveMinMbit over the seconds in which anything moved verify an edge from live traffic.
	LiveBytes   = 5 << 20
	LiveMinMbit = 1.0
	// FailureGap: a check forced by failing edges runs at most this often per path.
	FailureGap = time.Hour
	// FailingAfter: a path counts as failing after this long without a session.
	FailingAfter = 20 * time.Second
	// MaxNetworks are remembered (the least recently checked go first).
	MaxNetworks = 8
	// DiscoverTests is how many discovered edges are speed-tested.
	DiscoverTests = 5
	// LiveFresh: live traffic only counts when the edge moved something this recently.
	LiveFresh = 5 * time.Minute
	// LiveGap: a live verification is written at most this often per path.
	LiveGap = time.Hour
)

// How an edge list was last verified.
const (
	HowLive  = "live"
	HowSpeed = "speed"
	HowScan  = "scan"
)

// Scan is what is known about one path on one network.
type Scan struct {
	Edges    []string `json:"edges"`    // best first; the first is the one in use
	Verified int64    `json:"verified"` // unix ms, 0 = not yet
	How      string   `json:"how"`
	Checked  int64    `json:"checked"` // unix ms of the last check
	Failed   int64    `json:"failed"`  // unix ms of the last check that found nothing
}

// Records are the scans per network id and path id.
type Records map[string]map[string]Scan

// Get returns the scan of path on net.
func (r Records) Get(net, path string) (Scan, bool) {
	s, ok := r[net][path]
	return s, ok
}

// Stored are the edges stored for path on net, best first.
func (r Records) Stored(net, path string) []string { return slices.Clone(r[net][path].Edges) }

// Put stores rec for each of ids on net; beyond MaxNetworks the network checked longest ago is forgotten.
func (r Records) Put(net string, ids []string, rec Scan) {
	if r[net] == nil {
		r[net] = map[string]Scan{}
	}
	for _, id := range ids {
		rec.Edges = slices.Clone(rec.Edges)
		r[net][id] = rec
	}
	for len(r) > MaxNetworks {
		oldest, at := "", int64(-1)
		for n, m := range r {
			if n == net {
				continue
			}
			var last int64
			for _, s := range m {
				last = max(last, s.Checked, s.Verified)
			}
			if at < 0 || last < at {
				oldest, at = n, last
			}
		}
		if oldest == "" {
			break
		}
		delete(r, oldest)
	}
}

// Prune forgets the records of paths that are gone.
func (r Records) Prune(alive map[string]bool) {
	for n, m := range r {
		for id := range m {
			if !alive[id] {
				delete(m, id)
			}
		}
		if len(m) == 0 {
			delete(r, n)
		}
	}
}

// SpeedPasses: a speed test through one edge passed (no error, down and up fast enough).
func SpeedPasses(down, up float64, errText string) bool {
	return errText == "" && down >= MinDownMbit && up >= MinUpMbit
}

// LiveVerified: an edge carried bytes (received and sent) in activeS seconds of activity: enough, at a normal rate.
func LiveVerified(bytes, activeS int64) bool {
	return bytes >= LiveBytes && activeS > 0 && float64(bytes)*8/1e6/float64(activeS) >= LiveMinMbit
}

// Due says whether the scheduled check of a path is due: every is the setting (0 = off), rec what is stored (nil = nothing).
func Due(every time.Duration, rec *Scan, now time.Time) bool {
	if every <= 0 {
		return false
	}
	if rec == nil {
		return true
	}
	last := max(rec.Verified, rec.Checked)
	n := now.UnixMilli()
	return last == 0 || n < last || n-last >= every.Milliseconds()
}

// FailureAllowed: a check forced by failing edges may run now (once an hour per path).
func FailureAllowed(last *time.Time, now time.Time) bool {
	return last == nil || now.Before(*last) || now.Sub(*last) >= FailureGap
}

// FailureWatch names a path whose edges keep failing.
type FailureWatch struct {
	mu    sync.Mutex
	id    string
	since time.Time
}

// Update is fed with the tunnel state; it returns the path id once its connect has failed or not come up for FailingAfter.
func (w *FailureWatch) Update(failed, connecting bool, id string, now time.Time) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if id == "" || !(failed || connecting) {
		w.id = ""
		return ""
	}
	if w.id != id {
		w.id, w.since = id, now
	}
	if failed || now.Sub(w.since) >= FailingAfter {
		return id
	}
	return ""
}

// EdgeUse is what the live tunnel moved through one edge (carrier.EdgeStat).
type EdgeUse struct {
	Addr    string
	Bytes   int64 // received and sent
	ActiveS int64
	LastAt  int64 // unix seconds
}

// LearnFromTraffic: an edge that carried LiveBytes at a normal rate in the last minutes is verified. The record's best edge must be
// the one that did; a path with no record yet gets one from its live list (that edge first). It returns the new record and true when
// something should be stored; lastLive (unix ms of the last live write for this path, 0 = never) rate-limits it to once an hour.
func LearnFromTraffic(rec *Scan, use []EdgeUse, lastLive int64, now time.Time) (Scan, bool) {
	nowMs := now.UnixMilli()
	var good *EdgeUse
	for i := range use {
		u := &use[i]
		if LiveVerified(u.Bytes, u.ActiveS) && u.LastAt*1000 > nowMs-LiveFresh.Milliseconds() {
			good = u
			break
		}
	}
	if good == nil {
		return Scan{}, false
	}
	if rec != nil && len(rec.Edges) > 0 && rec.Edges[0] != good.Addr {
		return Scan{}, false
	}
	if lastLive != 0 && nowMs >= lastLive && nowMs-lastLive < LiveGap.Milliseconds() {
		return Scan{}, false
	}
	var base []string
	var out Scan
	if rec != nil {
		base, out = rec.Edges, *rec
	} else {
		for _, u := range use {
			base = append(base, u.Addr)
		}
	}
	list := []string{good.Addr}
	for _, e := range base {
		if e != good.Addr {
			list = append(list, e)
		}
	}
	out.Edges, out.Verified, out.How = list, nowMs, HowLive
	return out, true
}

// Ops are the three things the sequence needs; the agent's are real, tests use a fake.
type Ops interface {
	// Speed runs a speed test through edge only (capped): did it pass?
	Speed(ctx context.Context, edge string) bool
	// Rank handshake-ranks edges: the ones that answered, best first.
	Rank(ctx context.Context, edges []string) []string
	// Discover ranks known (own and stored edges) with about 100 random Cloudflare addresses: the best few, best first.
	Discover(ctx context.Context, known []string) []string
}

// Outcome is what Verify found: the new list (best first) and how it was verified, or Passed false (keep the old list).
type Outcome struct {
	Edges  []string
	How    string
	Passed bool
}

// Verify is the check of one path. Unless direct ("scan now" runs step 3 at once):
//  1. (passive proof is LearnFromTraffic, done before this is called);
//  2. speed-test the best stored edge, then the second one; the first that passes is the answer, no scan;
//  3. else handshake-rank the remaining stored edges and speed-test the best; if it fails, discovery: handshake-rank the known edges
//     plus random Cloudflare addresses, speed-test the top DiscoverTests and keep the ones that pass (best first).
//
// With direct, step 3 starts with all stored edges as the remaining ones. Nothing passing is a failure: keep the old list.
func Verify(ctx context.Context, ops Ops, stored, own []string, direct bool) Outcome {
	known := dedup(append(slices.Clone(own), stored...))
	rest := stored
	if !direct {
		for _, e := range stored[:min(2, len(stored))] {
			if ops.Speed(ctx, e) {
				return Outcome{Edges: append([]string{e}, without(stored, e)...), How: HowSpeed, Passed: true}
			}
		}
		rest = stored[min(2, len(stored)):]
	}
	if len(rest) > 0 {
		ranked := ops.Rank(ctx, rest)
		if len(ranked) > 0 {
			best := ranked[0]
			if ops.Speed(ctx, best) {
				out := []string{best}
				out = append(out, without(ranked, best)...)
				for _, e := range rest {
					if e != best && !slices.Contains(ranked, e) {
						out = append(out, e)
					}
				}
				return Outcome{Edges: out, How: HowSpeed, Passed: true}
			}
		}
	}
	found := ops.Discover(ctx, known)
	var passed []string
	for _, e := range found[:min(DiscoverTests, len(found))] {
		if ops.Speed(ctx, e) {
			passed = append(passed, e)
		}
	}
	if len(passed) > 0 {
		return Outcome{Edges: passed, How: HowScan, Passed: true}
	}
	return Outcome{Edges: stored}
}

func dedup(l []string) []string {
	var out []string
	for _, s := range l {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func without(l []string, x string) []string {
	var out []string
	for _, s := range l {
		if s != x {
			out = append(out, s)
		}
	}
	return out
}
