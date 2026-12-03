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

func httpClient(dial dialFunc, tune func(*http.Transport)) *http.Client {
	var tr *http.Transport
	if dial != nil {
		tr = &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) }, DisableKeepAlives: true}
	} else {
		tr = http.DefaultTransport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
	}
	if tune != nil {
		tune(tr)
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

// fetchOne downloads one URL: through the agent's own tunnel when it is up, else direct (also when the tunnel's attempt failed).
func (a *Agent) fetchOne(ctx context.Context, url string) (sub.Result, error) {
	if dial := a.tunnelDial(); dial != nil {
		c := httpClient(dial, a.httpTune)
		res, err := sub.Fetch(ctx, c, url)
		c.CloseIdleConnections()
		if err == nil || answered(err) {
			return res, err
		}
		a.log.Debug("subscription through the tunnel failed, trying direct", "err", err)
	}
	c := httpClient(nil, a.httpTune)
	defer c.CloseIdleConnections()
	return sub.Fetch(ctx, c, url)
}

// answered is true for an error that comes with the server's answer (the content is unusable), as opposed to not getting one
// (DNS, connect, TLS, timeout, HTTP error status): a mirror would say the same, so only the second kind moves on to the mirrors.
func answered(err error) bool {
	return errors.Is(err, sub.ErrForeign) || errors.Is(err, sub.ErrNoEntries)
}

// fetch downloads the subscription from the main URL and, when that fails to answer, from the mirrors in order (same User-Agent, through
// the tunnel when it is up, else direct); the first good answer is used. A subscription with foreign links (vless://, ...) is refused
// as a whole, like the app does. src says which URL answered: 0 = the main one, n = the n-th mirror. No URL is ever logged: they are
// secrets, and the errors of sub.Fetch carry none.
func (a *Agent) fetch(ctx context.Context) (res sub.Result, src int, err error) {
	if a.fetchHook != nil {
		res, err = a.fetchHook(ctx)
		return res, 0, err
	}
	res, err = a.fetchOne(ctx, a.cfg.Client.Subscription)
	if err == nil || answered(err) {
		return res, 0, err
	}
	a.mu.Lock()
	mirrors := append([]string(nil), a.mirrors...)
	a.mu.Unlock()
	first := err
	for i, m := range mirrors {
		if ctx.Err() != nil {
			break
		}
		r, merr := a.fetchOne(ctx, m)
		if merr == nil || answered(merr) {
			a.log.Warn("the subscription's main address failed; a mirror answered", "mirror", i+1, "of", len(mirrors), "main_err", first)
			return r, i + 1, merr
		}
		a.log.Debug("mirror failed", "mirror", i+1, "err", merr)
	}
	if len(mirrors) > 0 {
		first = fmt.Errorf("%w (and %d mirror(s) failed too)", first, len(mirrors))
	}
	return sub.Result{}, 0, first
}

// Refresh fetches the subscription now and applies it. A failure keeps the servers the agent has.
func (a *Agent) Refresh(ctx context.Context) error {
	res, src, err := a.fetch(ctx)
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
	a.subSrc = src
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
	a.keepMirrors(res.Mirrors, src)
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
	a.loadMirrors()
	a.log.Info("using the saved subscription", "paths", len(res.Entries))
	return true
}

// The mirrors are kept next to the cache (0600, one URL per line): they are secrets like the main URL, so they stay out of paths.json.
const mirrorsFile = "subscription.mirrors"

// keepMirrors remembers the mirrors a good answer listed. The main URL's answer is the authority (no header = no mirrors); a mirror's
// answer replaces the list only when it lists some.
func (a *Agent) keepMirrors(list []string, src int) {
	if src > 0 && len(list) == 0 {
		return
	}
	a.mu.Lock()
	same := strings.Join(a.mirrors, "\n") == strings.Join(list, "\n")
	a.mirrors = append([]string(nil), list...)
	a.mu.Unlock()
	if same {
		return
	}
	p := filepath.Join(a.dir, mirrorsFile)
	if len(list) == 0 {
		_ = os.Remove(p)
		return
	}
	if err := writeFileAtomic(p, []byte(strings.Join(list, "\n")+"\n")); err != nil {
		a.log.Warn("could not save the subscription mirrors", "err", err)
	}
}

func (a *Agent) loadMirrors() {
	b, err := os.ReadFile(filepath.Join(a.dir, mirrorsFile))
	if err != nil {
		return
	}
	list := sub.ParseMirrors([]string{strings.ReplaceAll(string(b), "\n", ",")})
	a.mu.Lock()
	a.mirrors = list
	a.mu.Unlock()
}
