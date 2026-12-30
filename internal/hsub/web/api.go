package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/qr"
	"hstun/internal/hsub/reports"
	"hstun/internal/hsub/users"
)

func (w *Web) readFile() (*users.File, error) { return users.Read(w.cfg.UsersFile) }

func (w *Web) update(fn func(*users.File) error) error {
	err := users.Update(w.cfg.UsersFile, fn)
	if err == nil && w.o.Rec != nil {
		w.o.Rec.Kick()
	}
	return err
}

// fileErr turns a failed update into an API error: a refused value is the caller's mistake, anything else is ours.
func fileErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *apiError
	if errors.As(err, &ae) {
		return err
	}
	return badReq(err.Error())
}

// ---- nodes and inbounds ----

type nodeView struct {
	Name     string          `json:"name"`
	Addr     string          `json:"addr"`
	Enabled  bool            `json:"enabled"`
	OK       bool            `json:"ok"`
	Err      string          `json:"error,omitempty"`
	Checked  int64           `json:"checked,omitempty"`
	Agent    string          `json:"agent,omitempty"`
	Host     string          `json:"host,omitempty"`
	Inbounds []agent.Inbound `json:"inbounds"`
	Users    int             `json:"users"` // panel users that have an inbound here
}

func (w *Web) nodeViews(f *users.File) []nodeView {
	snap := map[string]panel.NodeState{}
	if w.o.Rec != nil {
		for _, s := range w.o.Rec.Snapshot() {
			snap[s.Name] = s
		}
	}
	out := make([]nodeView, 0, len(f.Nodes))
	for _, n := range f.Nodes {
		v := nodeView{Name: n.Name, Addr: n.Addr, Enabled: n.Enabled, Inbounds: []agent.Inbound{}}
		if s, ok := snap[n.Name]; ok {
			v.OK, v.Err, v.Checked, v.Agent, v.Host = s.OK, s.Err, s.Checked, s.Agent, s.Host
			if s.Inbounds != nil {
				v.Inbounds = s.Inbounds
			}
		} else if n.Enabled {
			v.Err = "not read yet"
		} else {
			v.Err = "disabled"
		}
		for _, u := range f.Users {
			for _, a := range u.Attach {
				if a.Node == n.Name {
					v.Users++
					break
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func (w *Web) nodes(r *http.Request, s *session) (any, error) {
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	return map[string]any{"nodes": w.nodeViews(f)}, nil
}

type nodeBody struct {
	Name    string `json:"name"`
	Join    string `json:"join"`
	NoCheck bool   `json:"no_check"`
	Enabled *bool  `json:"enabled"`
}

func (w *Web) nodeAdd(r *http.Request, s *session) (any, error) {
	var b nodeBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	n, err := panel.ParseNodeJoin(b.Name, b.Join)
	if err != nil {
		return nil, badReq(err.Error())
	}
	var found string
	if !b.NoCheck {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		api := w.node(n)
		info, err := api.Info(ctx)
		if err != nil {
			return nil, badReq("the agent did not answer: " + scrubErr(err))
		}
		ibs, err := api.Inbounds(ctx)
		if err != nil {
			return nil, badReq("the agent answered, but not the inbound list: " + scrubErr(err))
		}
		found = info.Host
		_ = ibs
	}
	if err := w.update(func(f *users.File) error {
		if f.FindNode(n.Name) != nil {
			return conflict("a node with this name exists")
		}
		f.Nodes = append(f.Nodes, n)
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	w.audit(s.user, w.clientIP(r), "node-add", n.Name, found)
	return map[string]string{"name": n.Name}, nil
}

func scrubErr(err error) string {
	m := err.Error()
	if len(m) > 300 {
		m = m[:300]
	}
	return m
}

func (w *Web) nodeSet(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	var b nodeBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	var nn users.Node
	if b.Join != "" {
		var err error
		if nn, err = panel.ParseNodeJoin(name, b.Join); err != nil {
			return nil, badReq(err.Error())
		}
	}
	if err := w.update(func(f *users.File) error {
		n := f.FindNode(name)
		if n == nil {
			return notFoundErr("no such node")
		}
		if b.Enabled != nil {
			n.Enabled = *b.Enabled
		}
		if b.Join != "" {
			n.Addr, n.Token, n.SPKI = nn.Addr, nn.Token, nn.SPKI
		}
		return nil
	}); err != nil {
		return nil, fileErr(err)
	}
	detail := ""
	if b.Enabled != nil {
		detail = map[bool]string{true: "enabled", false: "disabled"}[*b.Enabled]
	}
	if b.Join != "" {
		detail += " new-join"
	}
	w.audit(s.user, w.clientIP(r), "node-set", name, strings.TrimSpace(detail))
	return nil, nil
}

func (w *Web) nodeRemove(r *http.Request, s *session) (any, error) {
	name := r.PathValue("name")
	force := r.URL.Query().Get("force") == "1"
	if err := w.update(func(f *users.File) error { return panel.RemoveNode(f, name, force) }); err != nil {
		if strings.HasPrefix(err.Error(), "no node") {
			return nil, notFoundErr("no such node")
		}
		return nil, conflict(err.Error())
	}
	w.audit(s.user, w.clientIP(r), "node-remove", name, map[bool]string{true: "force"}[force])
	return nil, nil
}

type inboundView struct {
	Node string `json:"node"`
	agent.Inbound
}

func (w *Web) inbounds(r *http.Request, s *session) (any, error) {
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	out := []inboundView{}
	for _, n := range w.nodeViews(f) {
		for _, ib := range n.Inbounds {
			out = append(out, inboundView{Node: n.Name, Inbound: ib})
		}
	}
	return map[string]any{"inbounds": out}, nil
}

func (w *Web) nodeOf(name string) (users.Node, error) {
	f, err := w.readFile()
	if err != nil {
		return users.Node{}, err
	}
	n := f.FindNode(name)
	if n == nil || !n.Enabled {
		return users.Node{}, notFoundErr("no such node, or it is disabled")
	}
	return *n, nil
}

func nodeErr(err error) error {
	switch {
	case errors.Is(err, panel.ErrNotFound):
		return notFoundErr("the node does not know this inbound or path")
	}
	var re *panel.RejectedError
	if errors.As(err, &re) {
		return badReq(re.Msg)
	}
	return &apiError{http.StatusBadGateway, scrubErr(err)}
}

func (w *Web) inboundSessions(r *http.Request, s *session) (any, error) {
	n, err := w.nodeOf(r.PathValue("node"))
	if err != nil {
		return nil, err
	}
	ss, err := w.node(n).Sessions(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, nodeErr(err)
	}
	if ss == nil {
		ss = []agent.Session{}
	}
	return map[string]any{"sessions": ss}, nil
}

func (w *Web) pathAdd(r *http.Request, s *session) (any, error) {
	n, err := w.nodeOf(r.PathValue("node"))
	if err != nil {
		return nil, err
	}
	var b agent.NewPath
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	ps, err := w.node(n).AddPath(r.Context(), r.PathValue("id"), b)
	if err != nil {
		return nil, nodeErr(err)
	}
	w.audit(s.user, w.clientIP(r), "path-add", n.Name+"/"+r.PathValue("id"), b.ID+" "+b.Address)
	w.refresh()
	return map[string]any{"paths": ps}, nil
}

func (w *Web) pathRemove(r *http.Request, s *session) (any, error) {
	n, err := w.nodeOf(r.PathValue("node"))
	if err != nil {
		return nil, err
	}
	ps, err := w.node(n).RemovePath(r.Context(), r.PathValue("id"), r.PathValue("pid"))
	if err != nil {
		return nil, nodeErr(err)
	}
	w.audit(s.user, w.clientIP(r), "path-remove", n.Name+"/"+r.PathValue("id"), r.PathValue("pid"))
	w.refresh()
	return map[string]any{"paths": ps}, nil
}

func (w *Web) refresh() {
	if w.o.Rec != nil {
		w.o.Rec.Kick()
	}
}

// ---- dashboard ----

type alert struct {
	Level string `json:"level"` // error, warn
	Kind  string `json:"kind"`
	Text  string `json:"text"`
}

func (w *Web) dashboard(r *http.Request, s *session) (any, error) {
	f, err := w.readFile()
	if err != nil {
		return nil, err
	}
	now := w.now()
	nodes := w.nodeViews(f)
	var alerts []alert
	nodesUp, keys, sessions := 0, 0, 0
	for _, n := range nodes {
		if !n.Enabled {
			continue
		}
		if n.OK {
			nodesUp++
		} else {
			alerts = append(alerts, alert{"error", "node-down", n.Name + ": " + n.Err})
		}
		for _, ib := range n.Inbounds {
			keys += ib.Users
			sessions += ib.Sessions
			if !ib.Healthy {
				alerts = append(alerts, alert{"error", "inbound-unhealthy", n.Name + "/" + ib.ID + " has a service that is not active"})
			}
		}
	}
	type counts struct {
		Total, Enabled, Disabled, Expired, Over, Expiring int
	}
	var c counts
	var up, down int64
	online := 0
	for _, u := range f.Users {
		c.Total++
		switch {
		case !u.Enabled:
			c.Disabled++
		case u.Expire > 0 && now.Unix() >= u.Expire:
			c.Expired++
		case u.Over:
			c.Over++
			alerts = append(alerts, alert{"warn", "over-quota", u.Name + " used the whole quota"})
		default:
			c.Enabled++
		}
		if u.Enabled && u.Expire > 0 && u.Expire > now.Unix() && u.Expire-now.Unix() < 7*86400 {
			c.Expiring++
			alerts = append(alerts, alert{"warn", "expiring", u.Name + " expires in " + humanDays(u.Expire-now.Unix())})
		}
		uu, dd := u.UsedBytes()
		up, down = up+uu, down+dd
		for _, a := range u.Attach {
			online += a.Online
			if a.State == "error" {
				alerts = append(alerts, alert{"error", "attach-error", u.Name + " on " + a.Node + "/" + a.Inbound + ": " + a.Err})
			}
		}
		if u.Total > 0 && !u.Over && uu+dd >= u.Total*9/10 {
			alerts = append(alerts, alert{"warn", "near-quota", u.Name + " used more than 90% of the quota"})
		}
	}
	if len(f.Revoke) > 0 {
		alerts = append(alerts, alert{"warn", "revoke-pending", itoa(len(f.Revoke)) + " key(s) wait to be revoked (a node was not reachable)"})
	}
	sort.SliceStable(alerts, func(i, j int) bool { return alerts[i].Level == "error" && alerts[j].Level != "error" })
	if alerts == nil {
		alerts = []alert{}
	}
	return map[string]any{
		"version": w.o.Version, "now": now.Unix(),
		"nodes": map[string]int{"total": len(f.Nodes), "up": nodesUp},
		"keys":  keys, "sessions": sessions, "online": online,
		"users": c, "up": up, "down": down, "alerts": alerts, "pending_revoke": len(f.Revoke),
	}, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	if neg {
		d = append([]byte{'-'}, d...)
	}
	return string(d)
}

func humanDays(sec int64) string {
	if sec >= 86400 {
		return itoa(int(sec/86400)) + " day(s)"
	}
	return itoa(int(sec/3600)) + " hour(s)"
}

// ---- settings ----

type settingsView struct {
	PublicBase    string            `json:"public_base"`
	DefaultTitle  string            `json:"default_title"`
	DefaultPeriod int               `json:"default_interval"`
	Announce      string            `json:"announce"`
	AnnounceURL   string            `json:"announce_url"`
	AnnounceLang  map[string]string `json:"announce_lang"`
	Mirrors       []string          `json:"mirrors"`
	// read-only, from the config file
	BasePath     string `json:"base_path"`
	Listen       string `json:"listen"`
	PanelListen  string `json:"panel_listen"`
	Reconcile    string `json:"reconcile_interval"`
	Reports      bool   `json:"reports"`
	SettingsFile string `json:"settings_file"`
}

func (w *Web) settingsView() settingsView {
	c := w.o.Settings()
	v := settingsView{PublicBase: c.PublicBase, DefaultTitle: c.DefaultTitle, DefaultPeriod: c.DefaultPeriod, Announce: c.Announce, AnnounceURL: c.AnnounceURL,
		AnnounceLang: c.AnnounceLang, Mirrors: c.Mirrors, BasePath: c.BasePath, Listen: c.Listen, PanelListen: c.Panel.Listen,
		Reconcile: c.ReconcileEvery.D().String(), Reports: c.Reports, SettingsFile: c.SettingsFile}
	if v.AnnounceLang == nil {
		v.AnnounceLang = map[string]string{}
	}
	if v.Mirrors == nil {
		v.Mirrors = []string{}
	}
	return v
}

func (w *Web) settingsGet(r *http.Request, s *session) (any, error) { return w.settingsView(), nil }

type settingsBody struct {
	PublicBase    string            `json:"public_base"`
	DefaultTitle  string            `json:"default_title"`
	DefaultPeriod int               `json:"default_interval"`
	Announce      string            `json:"announce"`
	AnnounceURL   string            `json:"announce_url"`
	AnnounceLang  map[string]string `json:"announce_lang"`
	Mirrors       []string          `json:"mirrors"`
}

func (w *Web) settingsPut(r *http.Request, s *session) (any, error) {
	var b settingsBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	o := &config.Overlay{PublicBase: &b.PublicBase, DefaultTitle: &b.DefaultTitle, DefaultPeriod: &b.DefaultPeriod, Announce: &b.Announce,
		AnnounceURL: &b.AnnounceURL, AnnounceLang: b.AnnounceLang, Mirrors: b.Mirrors}
	if b.AnnounceLang == nil {
		o.AnnounceLang = map[string]string{}
	}
	if b.Mirrors == nil {
		o.Mirrors = []string{}
	}
	if _, err := o.Apply(w.cfg); err != nil {
		return nil, badReq(err.Error())
	}
	if err := o.Write(w.cfg.SettingsFile); err != nil {
		return nil, err
	}
	if w.o.OnSettings != nil {
		if err := w.o.OnSettings(); err != nil {
			return nil, err
		}
	}
	w.audit(s.user, w.clientIP(r), "settings", "", "")
	return w.settingsView(), nil
}

// ---- audit, reports, backup ----

func (w *Web) auditGet(r *http.Request, s *session) (any, error) {
	return map[string]any{"entries": w.readAudit(atoiDef(r.URL.Query().Get("n"), 200))}, nil
}

func (w *Web) reportsGet(r *http.Request, s *session) (any, error) {
	since := 24 * time.Hour
	if v := r.URL.Query().Get("since"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 && d <= 90*24*time.Hour {
			since = d
		}
	}
	if !w.o.Settings().Reports {
		return map[string]any{"enabled": false, "summaries": []any{}}, nil
	}
	rs, err := reports.Load(w.cfg.DataDir, w.now().Add(-since), "")
	if err != nil {
		return nil, err
	}
	sums := reports.Summarize(rs)
	problems := map[string][]string{}
	for _, u := range sums {
		if p := reports.Problems(u); len(p) > 0 {
			problems[u.User] = p
		}
	}
	return map[string]any{"enabled": true, "since": since.String(), "summaries": sums, "problems": problems}, nil
}

func (w *Web) backup(rw http.ResponseWriter, r *http.Request, s *session) {
	f, err := w.readFile()
	if err != nil {
		writeJSON(rw, 500, map[string]string{"error": err.Error()})
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Content-Disposition", `attachment; filename="hsub-users-`+w.now().UTC().Format("20060102-150405")+`.json"`)
	rw.Header().Set("Cache-Control", "no-store")
	w.audit(s.user, w.clientIP(r), "backup", "", "")
	_ = jsonEnc(rw, f)
}

func (w *Web) restore(r *http.Request, s *session) (any, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return nil, badReq("could not read the file")
	}
	f, err := users.Parse(b)
	if err != nil {
		return nil, badReq(err.Error())
	}
	now := w.now().Unix()
	// under the same lock as every other change; the keys of users and inbounds that the backup no longer has are queued for revocation,
	// and the revocations that were waiting stay
	if err := users.Update(w.cfg.UsersFile, func(cur *users.File) error {
		old := *cur
		*cur = *f
		for _, r := range old.Revoke {
			cur.AddRevoke(r.Node, r.Inbound, r.Name, r.Since)
		}
		for _, ou := range old.Users {
			nu := cur.Find(ou.Name)
			for _, oa := range ou.Attach {
				kept := false
				if nu != nil {
					for _, na := range nu.Attach {
						if na.Same(oa) {
							kept = true
						}
					}
				}
				if !kept {
					cur.AddRevoke(oa.Node, oa.Inbound, users.KeyName(ou.Name), now)
				}
			}
		}
		// a key that the backup wants again must not be revoked
		for _, u := range cur.Users {
			for _, a := range u.Attach {
				cur.DropRevoke(a.Node, a.Inbound, users.KeyName(u.Name))
			}
		}
		return nil
	}); err != nil {
		return nil, badReq(err.Error())
	}
	w.refresh()
	w.audit(s.user, w.clientIP(r), "restore", "", itoa(len(f.Users))+" users, "+itoa(len(f.Nodes))+" nodes")
	return map[string]int{"users": len(f.Users), "nodes": len(f.Nodes)}, nil
}

// ---- QR ----

func (w *Web) userQR(rw http.ResponseWriter, r *http.Request, s *session) {
	f, err := w.readFile()
	if err != nil {
		writeJSON(rw, 500, map[string]string{"error": err.Error()})
		return
	}
	u := f.Find(r.PathValue("name"))
	if u == nil {
		writeJSON(rw, 404, map[string]string{"error": "no such user"})
		return
	}
	url := w.userURL(u)
	if r.URL.Query().Get("mirror") != "" {
		ms := w.mirrorURLs(u)
		i := atoiDef(r.URL.Query().Get("mirror"), 1) - 1
		if i < 0 || i >= len(ms) {
			writeJSON(rw, 404, map[string]string{"error": "no such mirror"})
			return
		}
		url = ms[i]
	}
	if !strings.HasPrefix(url, "http") {
		writeJSON(rw, 409, map[string]string{"error": "set the public address of the subscription in Settings first"})
		return
	}
	c, err := qr.Encode(url)
	if err != nil {
		writeJSON(rw, 400, map[string]string{"error": err.Error()})
		return
	}
	rw.Header().Set("Content-Type", "image/svg+xml")
	rw.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(rw, c.SVG(6))
}

func (w *Web) userURL(u *users.User) string {
	c := w.o.Settings()
	p := "/" + c.BasePath + "/" + u.Token
	if c.PublicBase == "" {
		return p
	}
	return strings.TrimRight(c.PublicBase, "/") + p
}

func (w *Web) mirrorURLs(u *users.User) []string {
	c := w.o.Settings()
	var out []string
	for _, m := range c.Mirrors {
		out = append(out, strings.TrimRight(m, "/")+"/"+c.BasePath+"/"+u.Token)
	}
	return out
}
