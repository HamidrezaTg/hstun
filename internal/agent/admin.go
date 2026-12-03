package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"hstun/internal/paths"
)

// AdminHeader must be on a POST to the admin page: a browser cannot send it cross-origin without a preflight, so a web page cannot
// make the agent refresh.
const AdminHeader = "X-Hstun-Admin"

// Stats is the /stats document: the active client's stats plus an "agent" object with the subscription, the paths, which one is
// active and why it switched. It holds no secrets.
func (a *Agent) Stats() map[string]any {
	a.mu.Lock()
	r := a.cur
	a.mu.Unlock()
	m := map[string]any{}
	if r != nil {
		m = r.c.Stats()
	} else {
		m["role"] = "entry"
	}
	m["agent"] = a.agentStats(r)
	return m
}

type pathStat struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Carrier  string   `json:"carrier"`
	Server   string   `json:"server"`
	Active   bool     `json:"active"`
	Pinned   bool     `json:"pinned,omitempty"`
	PingMs   *int     `json:"ping_ms,omitempty"`
	DownMbit float64  `json:"down_mbit,omitempty"`
	UpMbit   float64  `json:"up_mbit,omitempty"`
	SpeedAt  int64    `json:"speed_at,omitempty"`
	Edges    []string `json:"edges,omitempty"`
	Verified string   `json:"edges_verified,omitempty"`
	VerifyAt int64    `json:"edges_verified_at,omitempty"`
	CheckAt  int64    `json:"edges_checked_at,omitempty"`
}

func (a *Agent) agentStats(r *run) map[string]any {
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	sub := map[string]any{"title": a.meta.Title, "interval": a.cfg.Client.SubscriptionInterval, "report_requested": a.meta.Report, "reports": a.cfg.Client.ReportOn() && a.meta.Report}
	if a.st.LastSub > 0 {
		sub["last_fetch"] = a.st.LastSub
	}
	if !a.subAt.IsZero() {
		sub["last_try"] = a.subAt.Unix()
	}
	if a.st.LastSub > 0 {
		if a.subSrc == 0 {
			sub["source"] = "main"
		} else {
			sub["source"] = fmt.Sprintf("mirror %d", a.subSrc) // never the URL
		}
	}
	sub["mirrors"] = len(a.mirrors)
	if a.subErr != "" {
		sub["last_error"] = a.subErr
	}
	if a.st.ReportTry > 0 {
		sub["last_report_try"] = a.st.ReportTry
	}
	var ps []pathStat
	for _, p := range a.all {
		ps = append(ps, a.pathStatLocked(p, net, r))
	}
	out := map[string]any{"subscription": sub, "server": a.group.Name, "group": a.group.Key, "paths": ps, "network": net, "events": a.events}
	if a.lastRace != nil {
		out["race"] = a.lastRace
	}
	if a.racing {
		out["racing"] = true
	}
	if best, ok := a.st.Best.Get(net, time.Now().UnixMilli()); ok {
		out["remembered"] = best // the path id: a subscription key, no secret
	}
	if r != nil {
		out["active"] = map[string]any{"id": r.path.ID, "name": r.path.Name, "carrier": r.path.Carrier, "since": r.start.Unix(), "why": r.why}
	}
	if a.cfg.Client.Path != "" {
		out["pin"] = a.cfg.Client.Path
	}
	return out
}

func (a *Agent) pathStatLocked(p paths.Path, net string, r *run) pathStat {
	s := pathStat{ID: p.ID, Name: p.Name, Carrier: p.Carrier, Server: p.Server, Active: r != nil && r.path.ID == p.ID}
	if pin := a.cfg.Client.Path; pin != "" {
		if q, ok := paths.FindPinned(a.group, pin); ok && q.ID == p.ID {
			s.Pinned = true
		}
	}
	if g, ok := a.ping[p.ID]; ok && g.OK {
		ms := g.Ms
		s.PingMs = &ms
	}
	if sp, ok := a.st.Speed[p.ID]; ok && sp.OK() {
		s.DownMbit, s.UpMbit, s.SpeedAt = sp.Down, sp.Up, sp.At
	}
	if e, ok := a.st.Edges.Get(net, p.ID); ok {
		s.Edges, s.CheckAt = e.Edges, e.Checked
		if e.Verified > 0 {
			s.Verified, s.VerifyAt = e.How, e.Verified
		} else {
			s.Verified = "none"
		}
	}
	return s
}

// serveAdmin runs the admin page (admin_listen) until ctx ends. The returned channel closes when it has stopped.
func (a *Agent) serveAdmin(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	addr := a.cfg.Client.AdminListen
	if addr == "" {
		close(done)
		return done
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		a.log.Error("admin listen failed", "err", err)
		close(done)
		return done
	}
	h := http.NewServeMux()
	h.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.Stats())
	})
	h.HandleFunc("/sub/refresh", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get(AdminHeader) == "" {
			http.Error(w, "POST with the "+AdminHeader+" header", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := a.Refresh(r.Context()); err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "paths": len(a.Paths())})
	})
	h.HandleFunc("/edges/scan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get(AdminHeader) == "" {
			http.Error(w, "POST with the "+AdminHeader+" header", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"servers_ok": a.ScanNow(r.Context())})
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	go func() { defer close(done); _ = srv.Serve(l) }()
	return done
}
