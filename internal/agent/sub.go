package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hstun/internal/paths"
	"hstun/internal/sub"
)

// dialFunc opens a TCP connection to "host:port" through the tunnel.
type dialFunc func(ctx context.Context, addr string) (net.Conn, error)

func httpClient(dial dialFunc) *http.Client {
	var tr *http.Transport
	if dial != nil {
		tr = &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) }, DisableKeepAlives: true}
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
	}
	return &http.Client{Transport: tr}
}

// subMeta is what a fetch told about the subscription itself.
type subMeta struct {
	Title    string
	Report   bool
	Skipped  int
	Interval time.Duration
}

// fetch downloads the subscription: through the agent's own tunnel when it is up, else direct (also when the tunnel's attempt failed).
// A subscription with foreign links (vless://, ...) is refused as a whole, like the app does.
func (a *Agent) fetch(ctx context.Context) (sub.Result, error) {
	if a.fetchHook != nil {
		return a.fetchHook(ctx)
	}
	var res sub.Result
	var err error
	if dial := a.tunnelDial(); dial != nil {
		c := httpClient(dial)
		res, err = sub.Fetch(ctx, c, a.cfg.Client.Subscription)
		c.CloseIdleConnections()
		if err == nil || errors.Is(err, sub.ErrForeign) || errors.Is(err, sub.ErrNoEntries) {
			return res, err
		}
		a.log.Debug("subscription through the tunnel failed, trying direct", "err", err)
	}
	c := httpClient(nil)
	defer c.CloseIdleConnections()
	return sub.Fetch(ctx, c, a.cfg.Client.Subscription)
}

// Refresh fetches the subscription now and applies it. A failure keeps the servers the agent has.
func (a *Agent) Refresh(ctx context.Context) error {
	res, err := a.fetch(ctx)
	a.mu.Lock()
	a.subAt = time.Now()
	if err != nil {
		var fe *sub.ForeignError
		if errors.As(err, &fe) {
			err = fmt.Errorf("the subscription has %d link(s) the agent can't use (%s); ask for the hstun link", fe.Count, strings.Join(fe.Schemes, ", "))
		}
		a.subErr = err.Error()
		a.mu.Unlock()
		a.log.Warn("subscription refresh failed", "err", err)
		return err
	}
	a.subErr = ""
	a.mu.Unlock()
	meta := subMeta{Title: res.Title, Report: res.Report, Skipped: res.Skipped, Interval: res.Interval}
	changed, err := a.apply(res.Entries, meta)
	if err != nil {
		a.mu.Lock()
		a.subErr = err.Error()
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.st.LastSub = time.Now().UnixMilli()
	a.saveLocked()
	a.mu.Unlock()
	a.saveCache(res.Entries)
	if changed {
		a.log.Info("subscription updated", "paths", len(a.Paths()), "title", meta.Title)
	}
	return nil
}

// apply replaces the paths with the entries; changed says the list differs from what the agent had.
func (a *Agent) apply(entries []sub.Entry, meta subMeta) (bool, error) {
	var all []paths.Path
	for _, e := range entries {
		p, err := paths.FromEntry(e)
		if err != nil {
			continue
		}
		all = append(all, p)
	}
	if len(all) == 0 {
		return false, sub.ErrNoEntries
	}
	groups := paths.GroupPaths(all)
	a.mu.Lock()
	defer a.mu.Unlock()
	g, err := a.pickGroup(groups)
	if err != nil {
		return false, err
	}
	changed := len(a.all) != len(all)
	if !changed {
		for i := range all {
			if a.all[i].ID != all[i].ID || a.all[i].Raw != all[i].Raw {
				changed = true
			}
		}
	}
	a.all, a.group = all, g
	a.meta = meta
	a.st.Report, a.st.Title = meta.Report, meta.Title
	alive := map[string]bool{}
	for _, p := range all {
		alive[p.ID] = true
	}
	a.st.Edges.Prune(alive)
	for id := range a.st.Speed {
		if !alive[id] {
			delete(a.st.Speed, id)
		}
	}
	return changed, nil
}

// pickGroup chooses the server the agent runs: the configured group (name or id), else the one it ran, else the first.
func (a *Agent) pickGroup(groups []paths.Group) (paths.Group, error) {
	if w := strings.TrimSpace(a.cfg.Client.Group); w != "" {
		for _, g := range groups {
			if strings.EqualFold(g.Name, w) || g.Key == w || g.Key == "g:"+w {
				return g, nil
			}
		}
		return paths.Group{}, fmt.Errorf("the subscription has no server named %q (it lists: %s)", w, groupNames(groups))
	}
	for _, g := range groups {
		if g.Key == a.group.Key && a.group.Key != "" {
			return g, nil
		}
	}
	return groups[0], nil
}

func groupNames(gs []paths.Group) string {
	var n []string
	for _, g := range gs {
		n = append(n, g.Name)
	}
	return strings.Join(n, ", ")
}

// The last good subscription is kept (it holds the secrets: 0600) so the agent can start while the panel is unreachable.
func (a *Agent) saveCache(entries []sub.Entry) {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Raw)
		b.WriteByte('\n')
	}
	if err := writeFileAtomic(filepath.Join(a.dir, "subscription.cache"), []byte(b.String())); err != nil {
		a.log.Warn("could not save the subscription cache", "err", err)
	}
}

func (a *Agent) loadCache() bool {
	b, err := os.ReadFile(filepath.Join(a.dir, "subscription.cache"))
	if err != nil {
		return false
	}
	res, err := sub.Parse(b, nil)
	if err != nil {
		return false
	}
	a.mu.Lock()
	rep, title := a.st.Report, a.st.Title
	a.mu.Unlock()
	if _, err := a.apply(res.Entries, subMeta{Title: title, Report: rep}); err != nil {
		return false
	}
	a.log.Info("using the saved subscription", "paths", len(res.Entries))
	return true
}
