package cfprobe

import (
	"context"
	"sort"
	"sync"
	"time"
)

// handshakeCost is the budget a level is assumed to need per new connection.
const handshakeCost = 8 << 10

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return -1
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func pct(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return -1
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

type hs struct {
	ms      float64
	outcome string
}

// burst opens k connections now (handshake only, nothing sent) and returns
// the outcomes once all finished or timed out.
func (t *Tester) burst(ctx context.Context, v Variant, k int) []hs {
	out := make([]hs, k)
	var wg sync.WaitGroup
	for i := 0; i < k; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			s, err := t.dial(ctx, v)
			s.close()
			out[i].ms = float64(time.Since(t0).Microseconds()) / 1000
			if err != nil {
				var tr Trial
				dialFail(&tr, err)
				out[i].outcome = tr.Outcome
				if tr.Outcome == "tls_error" || tr.Outcome == "dial_error" {
					out[i].outcome = classify(err)
					if out[i].outcome == "error" || out[i].outcome == "ok" {
						out[i].outcome = tr.Outcome
					}
				}
			} else {
				out[i].outcome = "ok"
			}
		}()
	}
	wg.Wait()
	return out
}

// settle measures n sequential handshakes half a second apart: the yardstick
// before and after a level.
func (t *Tester) settle(ctx context.Context, v Variant, n int) (medianMs float64, fails int) {
	var ms []float64
	for i := 0; i < n; i++ {
		if ctx.Err() != nil || t.budget.Remaining() < handshakeCost {
			break
		}
		for _, h := range t.burst(ctx, v, 1) {
			if h.outcome == "ok" {
				ms = append(ms, h.ms)
			} else if h.outcome != "budget" {
				fails++
			}
		}
		select {
		case <-time.After(max(10*time.Millisecond, t.cfg.Cooldown/20)):
		case <-ctx.Done():
		}
	}
	return median(ms), fails
}

// level opens k new TLS connections per second for secs seconds.
func (t *Tester) level(ctx context.Context, v Variant, k, secs int) Result {
	r := Result{Exp: "D", Name: "rate", V: v, Threshold: -1}
	before, beforeFail := t.settle(ctx, v, 5)
	var mu sync.Mutex
	var all []hs
	var wg sync.WaitGroup
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for sec := 0; sec < secs; sec++ {
		if ctx.Err() != nil || t.budget.Remaining() < int64(k)*handshakeCost {
			r.Notes = append(r.Notes, "stopped early: budget or time")
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := t.burst(ctx, v, k)
			mu.Lock()
			all = append(all, res...)
			mu.Unlock()
		}()
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	wg.Wait()
	var okMs []float64
	var fail, timeouts, resets, budget float64
	for _, h := range all {
		switch h.outcome {
		case "ok":
			okMs = append(okMs, h.ms)
		case "budget":
			budget++
		case "timeout":
			fail++
			timeouts++
		case "reset", "closed":
			fail++
			resets++
		default:
			fail++
		}
	}
	// give the path a moment, then the same yardstick again: is this host slower now?
	select {
	case <-time.After(t.cfg.Cooldown / 3):
	case <-ctx.Done():
	}
	after, afterFail := t.settle(ctx, v, 5)
	attempts := float64(len(all)) - budget
	r.Metrics = map[string]float64{
		"k": float64(k), "secs": float64(secs), "attempts": attempts, "ok": float64(len(okMs)), "fail": fail,
		"timeouts": timeouts, "resets": resets,
		"median_ms": median(okMs), "p95_ms": pct(okMs, 0.95),
		"before_median_ms": before, "before_fail": float64(beforeFail), "after_median_ms": after, "after_fail": float64(afterFail),
	}
	r.Cut = attempts > 0 && fail/attempts > 0.1
	r.Outcome = "ok"
	if r.Cut {
		r.Outcome = "failures"
	}
	return r
}

// ExpD measures connection-rate limits: each level opens K new TLS connections
// per second, handshakes only; levels run in random order with a pause between.
func (t *Tester) ExpD(ctx context.Context) []Result {
	c := &t.cfg
	levels := append([]int(nil), c.DLevels...)
	t.shuffle(len(levels), func(i, j int) { levels[i], levels[j] = levels[j], levels[i] })
	v := Variant{Factor: "base", ALPN: "http/1.1"}
	var out []Result
	for _, k := range levels {
		if ctx.Err() != nil || t.budget.Remaining() < int64(k)*handshakeCost {
			break
		}
		r := t.level(ctx, v, k, c.DSecs)
		c.Log("D %d/s: attempts=%.0f ok=%.0f fail=%.0f median=%.0fms after=%.0fms", k, r.Metrics["attempts"], r.Metrics["ok"], r.Metrics["fail"], r.Metrics["median_ms"], r.Metrics["after_median_ms"])
		out = append(out, r)
		select {
		case <-time.After(c.Cooldown):
		case <-ctx.Done():
		}
	}
	return out
}
