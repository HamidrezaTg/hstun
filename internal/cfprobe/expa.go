package cfprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hstun/internal/cfprobe/responder"
)

// maxSearchTrials bounds the work of one threshold search.
const maxSearchTrials = 24

func (t *Tester) trialFn(v Variant, dir string) func(context.Context, int64) Trial {
	if dir == "down" {
		return func(ctx context.Context, n int64) Trial { return t.down(ctx, v, n) }
	}
	return func(ctx context.Context, n int64) Trial { return t.up(ctx, v, n) }
}

// isCut says whether a failed trial looks like the path cutting the transfer
// (as opposed to a dial failure, an HTTP error or the budget).
func isCut(tr Trial) bool {
	switch tr.Outcome {
	case "blackhole", "reset", "closed", "timeout", "tls_alert":
		return tr.Body >= 0
	}
	return false
}

// Search finds the largest transfer on one fresh connection that still gets
// through in one direction. It first asks for max bytes: if that arrives there
// is no cut up to max; otherwise the bytes that arrived before the stall are the
// hint and a bisection around it (widening if the hint is wrong) finds the
// threshold to within res bytes. Every probe is a fresh connection.
func (t *Tester) Search(ctx context.Context, v Variant, dir string) Result {
	r := Result{Exp: "A", Name: "threshold", Dir: dir, V: v, Threshold: -1}
	fn := t.trialFn(v, dir)
	minN, maxN, res := t.cfg.MinBytes, t.cfg.MaxBytes, t.cfg.Resolution
	note := func(f string, a ...any) { r.Notes = append(r.Notes, fmt.Sprintf(f, a...)) }
	try := func(n int64) (Trial, bool) {
		tr := fn(ctx, n)
		r.Trials = append(r.Trials, tr)
		if tr.Outcome == "budget" || ctx.Err() != nil {
			note("stopped: byte or time budget")
			return tr, false
		}
		return tr, true
	}
	first, ok := try(maxN)
	if !ok {
		return r
	}
	r.Limit, r.ALPN, r.Outcome, r.Status = maxN, first.ALPN, first.Outcome, first.Status
	if first.OK {
		r.Cut, r.Threshold, r.Outcome = false, maxN, "ok"
		return r
	}
	if !isCut(first) {
		note("no measurement: %s %s", first.Outcome, first.Err)
		return r
	}
	r.Cut, r.Mode, r.StallMs = true, first.Outcome, first.StallMs
	x := first.Body
	lo, hi := int64(0), maxN // lo: known good (or 0), hi: known bad
	var loTrial *Trial
	probe := func(n int64) bool {
		if n <= lo || n >= hi {
			return true
		}
		tr, ok := try(n)
		if !ok {
			return false
		}
		switch {
		case tr.OK:
			lo = n
			c := tr
			loTrial = &c
		case isCut(tr):
			hi = n
		default: // dial error, 5xx...: one more try, otherwise give the step up
			tr, ok = try(n)
			if !ok {
				return false
			}
			if tr.OK {
				lo = n
				c := tr
				loTrial = &c
			} else if isCut(tr) {
				hi = n
			} else {
				note("inconclusive at %d bytes: %s", n, tr.Outcome)
				return false
			}
		}
		return true
	}
	// around the hint first: two probes usually pin it down
	step := max(res/2, 1024)
	if !probe(max(minN, x-step)) || !probe(x+step) {
		t.finishSearch(&r, lo, hi, x, loTrial)
		return r
	}
	for n := 0; hi-lo > res && n < maxSearchTrials; n++ {
		mid := (lo + hi) / 2
		if lo == 0 && mid < minN {
			mid = minN
			if mid >= hi {
				break
			}
		}
		if !probe(mid) {
			break
		}
	}
	t.finishSearch(&r, lo, hi, x, loTrial)
	return r
}

func (t *Tester) finishSearch(r *Result, lo, hi, x int64, lt *Trial) {
	r.Threshold = lo
	if lo == 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("cut below the smallest size tried (%d); %d bytes arrived", t.cfg.MinBytes, x))
		r.Threshold = x // the stall itself says how far it got
	}
	if lt != nil {
		over := lt.WireDown - lt.N
		if r.Dir == "up" {
			over = lt.WireUp - lt.N
		}
		r.ThresholdWire = lo + over
	}
	r.Notes = append(r.Notes, fmt.Sprintf("stall hint %d bytes, good up to %d, bad from %d", x, lo, hi))
}

// cumulative sends or fetches fixed-size requests one after another on ONE
// connection (keep-alive, or HTTP/2 streams) until it fails or `cap` bytes have
// moved; it tells whether the cut counts bytes per connection rather than per
// response.
func (t *Tester) cumulative(ctx context.Context, v Variant, dir string, piece, limit int64) Result {
	r := Result{Exp: "A", Name: "cumulative", Dir: dir, V: v, Threshold: -1, Limit: limit}
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		r.Outcome = "dial_error"
		r.Notes = append(r.Notes, err.Error())
		return r
	}
	r.ALPN = s.alpn
	var total int64
	start := time.Now()
	for total+piece <= limit {
		if t.budget.Remaining() < piece+overheadReserve || ctx.Err() != nil {
			r.Notes = append(r.Notes, "stopped: budget or time")
			r.Threshold = total
			return r
		}
		id := newID()
		var rs reqSpec
		if dir == "down" {
			rs = reqSpec{Method: "GET", URI: t.uri(v, "down", url.Values{"n": {strconv.FormatInt(piece, 10)}, "id": {id}})}
		} else {
			rs = reqSpec{Method: "POST", URI: t.uri(v, "up", url.Values{"n": {strconv.FormatInt(piece, 10)}, "id": {id}, "stall": {strconv.Itoa(int(t.cfg.Stall.Milliseconds() / 2))}}), Body: piece}
		}
		var got int64Counter
		var at atomicTime
		status := 0
		err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
			resp, e := s.send(ctx, rs)
			if e != nil {
				return e
			}
			defer resp.Body.Close()
			status = resp.StatusCode
			if resp.StatusCode != 200 {
				return nil
			}
			if dir == "down" {
				return drainTracked(resp.Body, piece, &got, &at)
			}
			b, e := io.ReadAll(io.LimitReader(resp.Body, 4096))
			var rep responder.Report
			if e == nil && json.Unmarshal(b, &rep) == nil {
				got.Add(rep.Received)
			}
			return e
		})
		if err == nil && !stalled && status == 200 && got.Load() == piece {
			total += piece
			continue
		}
		r.Cut, r.Threshold, r.Mode, r.Status = true, total+got.Load(), "blackhole", status
		if !stalled {
			r.Mode = classify(err)
			if err == nil {
				r.Mode = "http_" + strconv.Itoa(status)
				r.Cut = false
			}
		}
		r.StallMs = time.Since(start).Milliseconds()
		if dir == "up" && r.Cut {
			if rcv := t.fetchReceived(ctx, v, idOf(rs.URI)); rcv >= 0 {
				r.Threshold = total + rcv
			} else {
				r.Threshold = total
			}
		}
		r.Outcome = r.Mode
		return r
	}
	r.Threshold, r.Outcome = total, "ok"
	return r
}

func idOf(uri string) string {
	if _, qs, ok := strings.Cut(uri, "?"); ok {
		if q, err := url.ParseQuery(qs); err == nil {
			return q.Get("id")
		}
	}
	return ""
}

// ExpA runs the per-connection byte-cut measurements: down and up, HTTP/1.1 and
// HTTP/2 (where the profile and the edge allow), threshold search plus the
// one-connection cumulative check. Order is shuffled.
func (t *Tester) ExpA(ctx context.Context) []Result {
	type job struct {
		alpn, dir string
		cumul     bool
	}
	var jobs []job
	for _, alpn := range []string{"http/1.1", "h2"} {
		for _, dir := range []string{"down", "up"} {
			jobs = append(jobs, job{alpn, dir, false}, job{alpn, dir, true})
		}
	}
	t.shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	var out []Result
	for _, j := range jobs {
		if ctx.Err() != nil || t.budget.Remaining() < t.cfg.MinBytes+overheadReserve {
			break
		}
		v := Variant{Factor: "base", ALPN: j.alpn}
		if j.alpn == "h2" {
			v.Factor = "alpn"
		}
		var r Result
		if j.cumul {
			r = t.cumulative(ctx, v, j.dir, 8<<10, min(1<<20, t.cfg.MaxBytes))
		} else {
			r = t.Search(ctx, v, j.dir)
		}
		if j.alpn == "h2" && r.ALPN != "h2" {
			r.Notes = append(r.Notes, "h2 not negotiated (profile or edge): this ran as "+r.ALPN)
			if r.ALPN != "" {
				continue
			}
		}
		t.cfg.Log("A %s %s %s: cut=%v threshold=%d mode=%s", r.Name, j.alpn, j.dir, r.Cut, r.Threshold, r.Mode)
		out = append(out, r)
	}
	return out
}
