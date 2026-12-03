package cfprobe

import (
	"context"
	"strconv"
	"time"

	"hstun/internal/carrier"
)

// quick moves n bytes once on a fresh connection and reports how far it got.
// Unlike Search it does not look for the exact threshold: B compares variants.
func (t *Tester) quick(ctx context.Context, v Variant, dir string, n int64) Result {
	r := Result{Exp: "B", Name: "quick", Dir: dir, V: v, Threshold: -1, Limit: n}
	tr := t.trialFn(v, dir)(ctx, n)
	r.Trials = []Trial{tr}
	r.ALPN, r.Outcome, r.Status, r.Mode = tr.ALPN, tr.Outcome, tr.Status, tr.Outcome
	switch {
	case tr.OK:
		r.Threshold = n
	case isCut(tr):
		r.Cut, r.Threshold, r.StallMs = true, tr.Body, tr.StallMs
		if over := tr.WireDown - tr.Body; dir == "down" && over > 0 && tr.Body >= 0 {
			r.ThresholdWire = tr.WireDown
		} else if dir == "up" && tr.Body >= 0 {
			r.ThresholdWire = tr.WireUp
		}
	default:
		r.Mode = ""
		if tr.Err != "" {
			r.Notes = append(r.Notes, tr.Err)
		}
	}
	return r
}

// handshake does a TLS handshake with the variant's SNI and sends nothing: the
// only thing ever done towards third-party names.
func (t *Tester) handshake(ctx context.Context, v Variant) Result {
	r := Result{Exp: "B", Name: "handshake", V: v, Threshold: -1}
	if t.budget.Remaining() < overheadReserve {
		r.Outcome = "budget"
		return r
	}
	t0 := time.Now()
	s, err := t.dial(ctx, v)
	defer s.close()
	r.ALPN = s.alpn
	if err != nil {
		var tr Trial
		dialFail(&tr, err)
		r.Outcome = tr.Outcome
		r.Notes = append(r.Notes, tr.Err)
	} else {
		r.Outcome = "ok"
	}
	r.Metrics = map[string]float64{"ms": float64(time.Since(t0).Milliseconds())}
	return r
}

// front tries domain fronting: the TLS name is a well-known site, the Host
// header is ours. One tiny request; the answer is recorded, whatever it is.
func (t *Tester) front(ctx context.Context, v Variant) Result {
	r := Result{Exp: "B", Name: "front", V: v, Threshold: -1}
	tr := t.down(ctx, v, 1024)
	r.Trials = []Trial{tr}
	r.ALPN, r.Outcome, r.Status = tr.ALPN, tr.Outcome, tr.Status
	if tr.Outcome == "ok" {
		r.Notes = append(r.Notes, "the edge served our host under another SNI")
	}
	return r
}

type bjob struct {
	v      Variant
	dir    string // "" = handshake only
	n      int64
	fronts bool
}

// variants lists the one-factor-at-a-time variants of B.
func (t *Tester) variants() []Variant {
	c := &t.cfg
	var vs []Variant
	base := Variant{Factor: "base", ALPN: "http/1.1"}
	vs = append(vs, base)
	with := func(f string, label string, mod func(*Variant)) {
		v := base
		v.Factor, v.Label = f, label
		mod(&v)
		vs = append(vs, v)
	}
	for _, h := range c.OwnHosts {
		h := h
		with("sni", h, func(v *Variant) { v.SNI, v.Host = h, h })
	}
	for _, e := range c.Edges {
		e := e
		with("edge", e, func(v *Variant) { v.Edge = e })
	}
	for _, f := range c.Fingerprints {
		f := f
		if f == c.Fingerprint {
			continue
		}
		with("fp", f, func(v *Variant) { v.Fingerprint = f })
	}
	if carrier.FetchHello(c.Fingerprint) {
		with("alpn", "h2", func(v *Variant) { v.ALPN = "h2" })
	}
	with("shape", "method", func(v *Variant) { v.Method = "POST" }) // down by POST; up is POST already: PUT below
	with("shape", "put", func(v *Variant) { v.Method = "PUT" })
	for _, ct := range []string{"application/json", "text/plain", "image/png"} {
		ct := ct
		with("shape", "ct:"+ct, func(v *Variant) { v.ContentType = ct })
	}
	for _, p := range []string{"ext", "deep"} {
		p := p
		with("shape", "path:"+p, func(v *Variant) { v.PathShape = p })
	}
	for _, n := range []int{512, 4096, 16384} {
		n := n
		with("record", strconv.Itoa(n), func(v *Variant) { v.Record = n })
	}
	for _, n := range []int{100, 536, 1448} {
		n := n
		with("seg", strconv.Itoa(n), func(v *Variant) { v.Seg = n })
	}
	with("nodelay", "nagle", func(v *Variant) { v.Nagle = true })
	for _, r := range []int{16 << 10, 64 << 10, 256 << 10} {
		r := r
		with("pace", strconv.Itoa(r)+"B/s", func(v *Variant) { v.Rate = r })
	}
	with("ws", "websocket", func(v *Variant) { v.WS = true })
	return vs
}

// ExpB runs the dependence experiments: the same quick transfer under each
// variant, down and up, in random order; handshake-only checks for third-party
// names and the fronting attempt.
func (t *Tester) ExpB(ctx context.Context) []Result {
	c := &t.cfg
	var jobs []bjob
	for _, v := range t.variants() {
		for _, dir := range []string{"down", "up"} {
			n := c.QuickBytes
			if v.Rate > 0 {
				n = min(n, int64(v.Rate)*10) // at most about ten seconds
			}
			// a down request by PUT or an up request by GET make no sense
			if (v.Label == "put" && dir == "down") || (v.Label == "method" && dir == "up") {
				continue
			}
			jobs = append(jobs, bjob{v: v, dir: dir, n: n})
		}
	}
	for _, name := range c.SNIList {
		jobs = append(jobs, bjob{v: Variant{Factor: "sni", ALPN: "http/1.1", SNI: name, Label: name}})
	}
	if c.FrontSNI != "-" {
		jobs = append(jobs, bjob{v: Variant{Factor: "front", ALPN: "http/1.1", SNI: c.FrontSNI, Host: c.host(), Label: c.FrontSNI}, fronts: true})
	}
	t.shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	var out []Result
	for _, j := range jobs {
		if ctx.Err() != nil || t.budget.Remaining() < j.n+overheadReserve {
			break
		}
		var r Result
		switch {
		case j.fronts:
			r = t.front(ctx, j.v)
		case j.dir == "":
			r = t.handshake(ctx, j.v)
		default:
			r = t.quick(ctx, j.v, j.dir, j.n)
		}
		c.Log("B %s %s %s %s: cut=%v through=%d outcome=%s", r.V.Factor, r.V.Label, r.Name, j.dir, r.Cut, r.Threshold, r.Outcome)
		out = append(out, r)
	}
	return out
}
