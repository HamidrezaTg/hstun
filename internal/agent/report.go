package agent

import (
	"context"
	"slices"
	"time"

	"hstun/internal/diag"
	"hstun/internal/paths"
)

const reportLoopEvery = time.Minute

// reportsOn: the user did not turn them off and the subscription asked for them (header PTunnel-Report: 1).
func (a *Agent) reportsOn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Client.ReportOn() && a.meta.Report
}

// asn asks the subscription's /asn directly (never through the tunnel: the answer is about this host's own connection), once a day per
// network. The try counts, answered or not.
func (a *Agent) asn(ctx context.Context) {
	net := a.netFn()
	now := time.Now()
	a.mu.Lock()
	var rec *diag.NetRecord
	if r, ok := a.st.Diag.Nets[net]; ok {
		rec = &r
	}
	if !diag.ASNDue(rec, now.UnixMilli()) {
		a.mu.Unlock()
		return
	}
	a.st.Diag.WithNet(net, diag.NetInfo{Kind: "other", IPv6: hasGlobalIPv6()}, "")
	a.st.Diag.WithASN(net, 0, "", "", now.UnixMilli())
	a.saveLocked()
	a.mu.Unlock()
	r, err := diag.LookupASN(ctx, nil, nil, diag.Endpoint(a.cfg.Client.Subscription, "/asn"), "hstun-agent/"+a.version)
	if err != nil {
		a.log.Debug("asn lookup failed", "err", err)
		return
	}
	a.mu.Lock()
	a.st.Diag.WithASN(net, r.ASN, r.Org, r.CC, now.UnixMilli())
	a.saveLocked()
	a.mu.Unlock()
}

// buildReport is the report of the subscription's paths.
func (a *Agent) buildReport(now time.Time) (string, []string) {
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	var infos []diag.PathInfo
	var keys []string
	for _, p := range a.all {
		host := paths.ServerHost(p.Server)
		pi := diag.PathInfo{Key: diag.PathKey(p.Server, p.Carrier), Name: p.Name, Carrier: p.Carrier, Host: host, Own: p.Connect}
		for _, m := range a.st.Edges {
			if s, ok := m[p.ID]; ok {
				pi.Known = append(pi.Known, s.Edges...)
			}
		}
		if s, ok := a.st.Edges.Get(net, p.ID); ok {
			pi.Edges, pi.Verified, pi.How = s.Edges, s.Verified, s.How
		}
		if g, ok := a.ping[p.ID]; ok && g.OK {
			ms := g.Ms
			pi.Ping = &ms
		}
		if s, ok := a.st.Speed[p.ID]; ok && s.OK() {
			pi.HasSpeed, pi.Down, pi.Up = true, s.Down, s.Up
		}
		infos = append(infos, pi)
		keys = append(keys, pi.Key)
	}
	since := time.UnixMilli(a.st.Diag.Since)
	if a.st.Diag.Since == 0 {
		since = now
	}
	if a.st.ReportTry > 0 && a.st.ReportTry < now.UnixMilli() {
		since = time.UnixMilli(a.st.ReportTry)
	}
	return diag.Build(diag.Input{
		App: a.version, OS: diag.OS(), NetKind: "other", Ledger: a.st.Diag, Paths: infos, Log: a.ring.snapshot(), Now: now, Since: since,
	}), slices.Compact(keys)
}

// sendReport posts the report (through the tunnel when it is up, else direct). The try counts from now: a failure waits for the next day.
func (a *Agent) sendReport(ctx context.Context) {
	now := time.Now()
	a.mu.Lock()
	last := time.Time{}
	if a.st.ReportTry > 0 {
		last = time.UnixMilli(a.st.ReportTry)
	}
	a.mu.Unlock()
	if !diag.ReportDue(last, now, false) {
		return
	}
	body, keys := a.buildReport(now)
	a.mu.Lock()
	a.st.ReportTry = now.UnixMilli()
	a.saveLocked()
	a.mu.Unlock()
	url := diag.Endpoint(a.cfg.Client.Subscription, "/report")
	ua := "hstun-agent/" + a.version
	var err error
	if dial := a.tunnelDial(); dial != nil {
		_, err = diag.Post(ctx, dial, url, body, ua)
	}
	if dial := a.tunnelDial(); dial == nil || err != nil {
		_, err = diag.Post(ctx, nil, url, body, ua)
	}
	if err != nil {
		a.log.Warn("diagnostics report not sent", "err", err)
		return
	}
	a.mu.Lock()
	a.st.Diag.Reported(keys, now.UnixMilli())
	a.saveLocked()
	a.mu.Unlock()
	a.log.Info("diagnostics report sent", "bytes", len(body))
}

func (a *Agent) reportLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(15 * time.Second):
	}
	for {
		if a.reportsOn() {
			a.asn(ctx)
			a.sendReport(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(reportLoopEvery):
		}
	}
}
