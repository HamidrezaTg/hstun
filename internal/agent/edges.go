package agent

import (
	"context"
	"strings"
	"time"

	"hstun/internal/cfedge"
	"hstun/internal/client"
	"hstun/internal/edgecheck"
	"hstun/internal/paths"
)

const (
	edgeLoop   = time.Minute
	perTick    = 3 // servers checked in one look
	scanBudget = 30 * time.Second
)

// edgeEvery is the check period from edge_check (0 = off).
func (a *Agent) edgeEvery() time.Duration {
	switch a.cfg.Client.EdgeCheck {
	case "off":
		return 0
	case "48h":
		return 48 * time.Hour
	}
	return 24 * time.Hour
}

// learnFromTraffic is the passive proof: the stored best edge that carried 5 MB at a normal rate is verified, no test needed.
func (a *Agent) learnFromTraffic(r *run) {
	st := r.c.EdgeStats()
	if len(st) == 0 {
		return
	}
	use := make([]edgecheck.EdgeUse, len(st))
	for i, e := range st {
		use[i] = edgecheck.EdgeUse{Addr: e.Addr, Bytes: e.BytesRx + e.BytesTx, ActiveS: e.ActiveS, LastAt: e.LastAt}
	}
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	var rec *edgecheck.Scan
	if s, ok := a.st.Edges.Get(net, r.path.ID); ok {
		rec = &s
	}
	out, ok := edgecheck.LearnFromTraffic(rec, use, a.lastLv[net+"|"+r.path.ID], time.Now())
	if !ok {
		return
	}
	a.lastLv[net+"|"+r.path.ID] = out.Verified
	a.st.Edges.Put(net, a.matesLocked(r.path), out)
	a.saveLocked()
	a.log.Info("edge verified by live traffic", "path", r.path.Name, "edge", out.Edges[0])
}

// matesLocked are the ids of the paths with the same server and carrier: one check serves them all.
func (a *Agent) matesLocked(p paths.Path) []string {
	var ids []string
	for _, q := range a.all {
		if pathKey(q) == pathKey(p) {
			ids = append(ids, q.ID)
		}
	}
	if len(ids) == 0 {
		ids = []string{p.ID}
	}
	return ids
}

// edgeOps are the real operations of the sequence for one path.
type edgeOps struct {
	a *Agent
	p paths.Path
}

func (o edgeOps) Speed(ctx context.Context, edge string) bool {
	res, ok := o.a.speedOnce(ctx, o.p, []string{edge})
	return ok && edgecheck.SpeedPasses(res.DownMbit, res.UpMbit, res.Err)
}

func (o edgeOps) scan(ctx context.Context, known []string, random int) []string {
	cfg, err := ConfigFor(o.a.cfg, o.p, known)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, scanBudget)
	defer cancel()
	scan := func(ctx context.Context, addrs []string, tries int, timeout time.Duration) ([]client.EdgeResult, error) {
		return client.ScanEdgesDial(ctx, cfg, addrs, tries, timeout, nil, nil)
	}
	res, _ := cfedge.Run(ctx, scan, cfg.Client.Connect, nil, cfedge.Options{Random: random})
	return res.Best
}

func (o edgeOps) Rank(ctx context.Context, edges []string) []string { return o.scan(ctx, edges, 0) }
func (o edgeOps) Discover(ctx context.Context, known []string) []string {
	return o.scan(ctx, known, 100)
}

// isCloudflare asks once per path and edge list.
func (a *Agent) isCloudflare(ctx context.Context, p paths.Path) bool {
	k := p.ID + "|" + p.Server + "|" + strings.Join(p.Connect, ",")
	a.mu.Lock()
	v, ok := a.cf[k]
	a.mu.Unlock()
	if ok {
		return v
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cf, reason := cfedge.Check(cctx, p.Server, p.Connect, nil)
	if !cf && reason == "" && cctx.Err() != nil {
		return false // not remembered: asked again next time
	}
	a.mu.Lock()
	a.cf[k] = cf
	a.mu.Unlock()
	return cf
}

// checkPath runs the sequence for p (and its mates) and stores the outcome. It returns whether an edge passed.
func (a *Agent) checkPath(ctx context.Context, p paths.Path, direct bool) bool {
	net := a.netFn()
	a.mu.Lock()
	old, hasOld := a.st.Edges.Get(net, p.ID)
	a.mu.Unlock()
	var stored []string
	if hasOld {
		stored = old.Edges
	}
	out := edgecheck.Verify(ctx, edgeOps{a, p}, stored, p.Connect, direct)
	if a.netFn() != net || ctx.Err() != nil {
		return false // the network changed while it ran: what was measured belongs to the other one
	}
	now := time.Now().UnixMilli()
	a.mu.Lock()
	defer a.mu.Unlock()
	rec := old
	if out.Passed {
		rec = edgecheck.Scan{Edges: out.Edges, Verified: now, How: out.How, Checked: now}
	} else {
		rec.Checked, rec.Failed = now, now
	}
	a.st.Edges.Put(net, a.matesLocked(p), rec)
	a.saveLocked()
	a.log.Info("edge check", "path", p.Name, "passed", out.Passed, "how", out.How, "edges", len(out.Edges))
	return out.Passed
}

// ScanNow runs step 3 at once for every Cloudflare server (one path per server and carrier): returns how many got a working list,
// or -1 when none goes through Cloudflare.
func (a *Agent) ScanNow(ctx context.Context) int {
	net := a.netFn()
	cf, ok := 0, 0
	seen := map[string]bool{}
	for _, p := range a.Paths() {
		if a.netFn() != net {
			break
		}
		if seen[pathKey(p)] || !a.isCloudflare(ctx, p) {
			continue
		}
		seen[pathKey(p)] = true
		cf++
		if a.checkPath(ctx, p, true) {
			ok++
		}
	}
	if cf == 0 {
		return -1
	}
	return ok
}

// edgeTick is one look at the failing paths and at the schedule.
func (a *Agent) edgeTick(ctx context.Context) {
	every := a.edgeEvery()
	if every <= 0 {
		return
	}
	net := a.netFn()
	now := time.Now()
	a.mu.Lock()
	var failing []string
	for id := range a.failQ {
		failing = append(failing, id)
	}
	a.failQ = map[string]bool{}
	all := append([]paths.Path(nil), a.all...)
	a.mu.Unlock()
	byID := map[string]paths.Path{}
	for _, p := range all {
		byID[p.ID] = p
	}
	for _, id := range failing {
		p, ok := byID[id]
		if !ok {
			continue
		}
		a.mu.Lock()
		var last *time.Time
		if t, ok := a.failed[id]; ok {
			last = &t
		}
		a.mu.Unlock()
		if !edgecheck.FailureAllowed(last, now) || !a.isCloudflare(ctx, p) {
			continue
		}
		a.mu.Lock()
		a.failed[id] = now
		a.mu.Unlock()
		a.log.Warn("Cloudflare edges keep failing: checking them", "path", p.Name)
		a.checkPath(ctx, p, false)
	}
	done := 0
	seen := map[string]bool{}
	for _, p := range all {
		if done >= perTick || a.netFn() != net || ctx.Err() != nil {
			break
		}
		a.mu.Lock()
		var rec *edgecheck.Scan
		if s, ok := a.st.Edges.Get(net, p.ID); ok {
			rec = &s
		}
		a.mu.Unlock()
		if seen[pathKey(p)] || !edgecheck.Due(every, rec, now) {
			continue
		}
		seen[pathKey(p)] = true
		if !a.isCloudflare(ctx, p) {
			continue
		}
		a.checkPath(ctx, p, false)
		done++
	}
}

func (a *Agent) edgeLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Second):
	}
	for {
		a.edgeTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(edgeLoop):
		}
	}
}
