package panel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/hline"
	"hstun/internal/hsub/users"
)

// linesMaxAge is how long cached share lines are trusted before they are fetched again.
const linesMaxAge = 6 * time.Hour

// Reconciler makes the exits match the users file: it creates, limits, cuts and revokes keys through the agents, reads their usage and
// keeps each user's share lines. It is the only part of hsub that talks to the agents for users.
type Reconciler struct {
	Path     string
	Log      *slog.Logger
	Now      func() time.Time
	NewNode  func(users.Node) NodeAPI
	Interval time.Duration

	kick    chan struct{}
	clients map[string]NodeAPI // by address, token and pin: one HTTP client (and its connection) per node, not one per pass
	cmu     sync.Mutex         // guards clients
	mu      sync.Mutex         // one tick at a time
	own     atomic.Pointer[users.Stamp]
	snap    atomic.Pointer[[]NodeState]
}

// NodeState is what the last pass saw of one node: the web panel shows it.
type NodeState struct {
	Name     string          `json:"name"`
	OK       bool            `json:"ok"`
	Err      string          `json:"error,omitempty"`
	Checked  int64           `json:"checked,omitempty"` // Unix seconds of the pass
	Agent    string          `json:"agent,omitempty"`
	Host     string          `json:"host,omitempty"`
	Inbounds []agent.Inbound `json:"inbounds,omitempty"`
}

// Snapshot returns what the last pass saw of every node (empty before the first pass).
func (r *Reconciler) Snapshot() []NodeState {
	if p := r.snap.Load(); p != nil {
		return append([]NodeState(nil), *p...)
	}
	return nil
}

// Node returns the client of a node (one per address, token and pin).
func (r *Reconciler) Node(n users.Node) NodeAPI {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	return r.api(n)
}

// OwnStamp is the stamp of the users file right after this reconciler wrote it (zero before the first write). The server uses it to tell its
// own writes from other people's.
func (r *Reconciler) OwnStamp() users.Stamp {
	if p := r.own.Load(); p != nil {
		return *p
	}
	return users.Stamp{}
}

// New returns a Reconciler for the users file at path.
func New(path string, log *slog.Logger) *Reconciler {
	return &Reconciler{Path: path, Log: log, Now: time.Now, Interval: 30 * time.Second, kick: make(chan struct{}, 1),
		NewNode: func(n users.Node) NodeAPI { return NewHTTPNode(n) }}
}

// Kick asks for a pass soon (after the users file changed).
func (r *Reconciler) Kick() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// Run ticks until ctx ends.
func (r *Reconciler) Run(ctx context.Context) {
	t := time.NewTicker(r.Interval)
	defer t.Stop()
	r.tickLogged(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.kick:
			select { // let a burst of edits settle
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return
			}
		}
		r.tickLogged(ctx)
	}
}

func (r *Reconciler) tickLogged(ctx context.Context) {
	if err := r.Tick(ctx); err != nil {
		r.Log.Error("reconcile failed", "err", err)
	}
}

// view is what one node showed in this pass.
type view struct {
	api      NodeAPI
	err      error
	info     Info
	ibs      []agent.Inbound
	inbounds map[string]agent.Inbound
	users    map[string][]agent.User
}

// result is what one user's pass decided, to be merged into the file.
type result struct {
	name      string
	attach    []users.Attach
	over      bool
	nextReset int64
	oldNext   int64
	resetSpec string // Reset of the user when the pass began; a changed schedule is not overwritten
}

// Tick runs one pass.
func (r *Reconciler) Tick(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, err := users.Read(r.Path)
	if err != nil {
		return err
	}
	now := r.Now()
	if len(f.Nodes) == 0 {
		empty := []NodeState{}
		r.snap.Store(&empty)
		return nil
	}
	need := map[string]map[string]bool{}
	want := func(node, inbound string) {
		if need[node] == nil {
			need[node] = map[string]bool{}
		}
		if inbound != "" {
			need[node][inbound] = true
		}
	}
	for _, u := range f.Users {
		for _, a := range u.Attach {
			want(a.Node, a.Inbound)
		}
	}
	for _, rv := range f.Revoke {
		want(rv.Node, rv.Inbound)
	}
	for _, n := range f.Nodes {
		want(n.Name, "") // every enabled node is read, so the panel can show its inbounds
	}
	views := r.fetch(ctx, f, need)
	r.snapshot(f, views, now)

	var results []result
	for i := range f.Users {
		results = append(results, r.syncUser(ctx, &f.Users[i], views, now))
	}
	var done []users.Revoke
	for _, rv := range f.Revoke {
		v := views[rv.Node]
		if v == nil || f.FindNode(rv.Node) == nil || !f.FindNode(rv.Node).Enabled {
			done = append(done, rv) // the node is gone: nothing left to revoke
			continue
		}
		if v.err != nil {
			continue
		}
		err := v.api.Revoke(ctx, rv.Inbound, rv.Name)
		if err == nil || errors.Is(err, ErrNotFound) {
			done = append(done, rv)
			r.Log.Info("key revoked", "node", rv.Node, "inbound", rv.Inbound, "user", rv.Name)
		} else {
			r.Log.Warn("revoke failed, will retry", "node", rv.Node, "inbound", rv.Inbound, "err", err)
		}
	}
	return r.store(f, results, done, now)
}

func (r *Reconciler) snapshot(f *users.File, views map[string]*view, now time.Time) {
	out := make([]NodeState, 0, len(f.Nodes))
	for _, n := range f.Nodes {
		st := NodeState{Name: n.Name, Checked: now.Unix()}
		v := views[n.Name]
		switch {
		case !n.Enabled:
			st.Err = "disabled"
		case v == nil:
			st.Err = "not read"
		case v.err != nil:
			st.Err = trim(v.err.Error())
		default:
			st.OK, st.Agent, st.Host = true, v.info.Agent, v.info.Host
			for _, ib := range v.ibs {
				st.Inbounds = append(st.Inbounds, ib)
			}
			sort.Slice(st.Inbounds, func(i, j int) bool { return st.Inbounds[i].ID < st.Inbounds[j].ID })
		}
		out = append(out, st)
	}
	r.snap.Store(&out)
}

// fetch reads every needed node in parallel.
func (r *Reconciler) fetch(ctx context.Context, f *users.File, need map[string]map[string]bool) map[string]*view {
	out := map[string]*view{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for node, set := range need {
		n := f.FindNode(node)
		if n == nil || !n.Enabled {
			continue
		}
		api := r.Node(*n)
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := &view{api: api, inbounds: map[string]agent.Inbound{}, users: map[string][]agent.User{}}
			cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			ibs, err := v.api.Inbounds(cctx)
			if err != nil {
				v.err = err
			} else {
				v.ibs = ibs
				if inf, err := v.api.Info(cctx); err == nil {
					v.info = inf
				}
				for _, ib := range ibs {
					v.inbounds[ib.ID] = ib
				}
				for in := range set {
					if _, ok := v.inbounds[in]; !ok {
						continue
					}
					us, err := v.api.Users(cctx, in)
					if err != nil {
						v.err = err
						break
					}
					v.users[in] = us
				}
			}
			mu.Lock()
			out[node] = v
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// api returns the client of a node, made once for as long as its address, token and pin stay the same.
func (r *Reconciler) api(n users.Node) NodeAPI {
	k := n.Addr + "|" + n.Token + "|" + n.SPKI
	if a, ok := r.clients[k]; ok {
		return a
	}
	if r.clients == nil || len(r.clients) > 64 {
		r.clients = map[string]NodeAPI{}
	}
	a := r.NewNode(n)
	r.clients[k] = a
	return a
}

func activeKey(us []agent.User, name string) *agent.User {
	for i := range us {
		if us[i].Name == name && us[i].State == "active" {
			return &us[i]
		}
	}
	return nil
}

// label is the exit part of the line names: the node name, with the inbound when the user has two inbounds on one node.
func label(u *users.User, a users.Attach) string {
	n := 0
	for _, o := range u.Attach {
		if o.Node == a.Node {
			n++
		}
	}
	if n > 1 {
		return a.Node + "-" + a.Inbound
	}
	return a.Node
}

func trim(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// syncUser decides and applies everything for one user.
func (r *Reconciler) syncUser(ctx context.Context, u *users.User, views map[string]*view, now time.Time) result {
	res := result{name: u.Name, over: u.Over, nextReset: u.NextReset, oldNext: u.NextReset, resetSpec: u.Reset}
	res.attach = append([]users.Attach(nil), u.Attach...)
	for i := range res.attach {
		res.attach[i].Paths = append([]string(nil), res.attach[i].Paths...)
	}
	active := u.Enabled && (u.Expire == 0 || now.Unix() < u.Expire)
	key := users.KeyName(u.Name)

	// the reset schedule
	period := u.Reset
	if period == "daily" || period == "weekly" || period == "monthly" {
		switch {
		case u.NextReset == 0:
			res.nextReset = NextReset(now, period, u.ResetDay, u.Created)
		case now.Unix() >= u.NextReset:
			res.nextReset = NextReset(now, period, u.ResetDay, u.Created)
			for i := range res.attach {
				res.attach[i].NeedReset = true
			}
			r.Log.Info("quota period ended", "user", u.Name)
		}
	} else {
		res.nextReset = 0
	}

	// pass 1: read the keys, apply resets
	keys := make([]*agent.User, len(res.attach))
	for i := range res.attach {
		a := &res.attach[i]
		v := views[a.Node]
		switch {
		case v == nil:
			a.State, a.Err = "error", "the node is disabled or unknown"
			continue
		case v.err != nil:
			a.State, a.Err = "error", trim(v.err.Error())
			continue
		}
		if _, ok := v.inbounds[a.Inbound]; !ok {
			a.State, a.Err = "error", "the inbound is not on this node"
			continue
		}
		k := activeKey(v.users[a.Inbound], key)
		if k != nil && a.NeedReset {
			if _, err := v.api.PatchUser(ctx, a.Inbound, key, agent.UserPatch{ResetUsage: true}); err != nil {
				a.Err = trim("reset: " + err.Error())
			} else {
				a.NeedReset = false
				k.Up, k.Down = 0, 0
				if k.Quota > 0 { // a cut for the old period ends with it; pass 2 sets the limit again if needed
					k.OverQuota = false
				}
			}
		} else if k == nil {
			a.NeedReset = false
		}
		keys[i] = k
		a.Seen = now.Unix()
		if k != nil {
			a.KeyID, a.Up, a.Down, a.LifeUp, a.LifeDown, a.Online, a.LastSeen = k.ID, k.Up, k.Down, k.LifetimeUp, k.LifetimeDn, k.Sessions, k.LastSeen
		} else {
			a.KeyID, a.Up, a.Down, a.Online = "", 0, 0, 0
		}
	}
	var used int64
	for _, a := range res.attach {
		used += a.Up + a.Down
	}
	over := u.Total > 0 && used >= u.Total
	res.over = over
	cut := !active || over
	wantExp := ExpiryDate(u.Expire)

	// pass 2: bring each exit to the wanted state
	for i := range res.attach {
		a := &res.attach[i]
		v := views[a.Node]
		if v == nil || v.err != nil {
			continue
		}
		if _, ok := v.inbounds[a.Inbound]; !ok {
			continue
		}
		k := keys[i]
		a.Err = ""
		if k == nil {
			if !active || over {
				a.State = "cut"
				continue
			}
			nu, err := v.api.AddUser(ctx, a.Inbound, agent.NewUser{Name: key, Expires: wantExp, Mbit: u.Mbit})
			if err != nil {
				a.State, a.Err = "error", trim("add key: "+err.Error())
				continue
			}
			r.Log.Info("key created", "user", u.Name, "node", a.Node, "inbound", a.Inbound)
			k = &nu
			a.KeyID = nu.ID
		}
		var p agent.UserPatch
		changed := false
		if !sameExpiry(k.Expires, wantExp) {
			p.Expires, changed = &wantExp, true
		}
		used := k.Up + k.Down
		if cut {
			if k.Quota == 0 || k.Quota > used {
				q, none := max(int64(1), used), "none"
				p.Quota, p.Reset, changed = &q, &none, true
			}
		} else if k.Quota != 0 {
			q, none := int64(0), "none"
			p.Quota, p.Reset, changed = &q, &none, true
		}
		if changed {
			if _, err := v.api.PatchUser(ctx, a.Inbound, key, p); err != nil {
				a.State, a.Err = "error", trim("set limits: "+err.Error())
				continue
			}
		}
		a.State = "ok"
		if cut {
			a.State = "cut"
		}
		// share lines
		lab := label(u, *a)
		wantFor := a.KeyID + "|" + strings.Join(a.Paths, ",") + "|" + lab
		if a.LinesFor != wantFor || len(a.Lines) == 0 || now.Sub(time.Unix(a.LinesAt, 0)) > linesMaxAge {
			ls, err := v.api.Lines(ctx, a.Inbound, key, a.Paths, lab)
			if err != nil {
				a.Err = trim("lines: " + err.Error())
				continue
			}
			var out []users.HLine
			for _, it := range ls.Lines {
				if _, err := hline.Parse(it.Line); err != nil {
					a.Err = trim(fmt.Sprintf("lines: %q is not a valid share line", it.Name))
					out = nil
					break
				}
				out = append(out, users.HLine{Name: it.Name, Line: it.Line})
			}
			if out != nil {
				a.Lines, a.LinesAt, a.LinesFor = out, now.Unix(), wantFor
			}
		}
	}
	return res
}

// store merges the results into the file as it is now (an edit made during the pass is kept) and writes it when something changed.
func (r *Reconciler) store(f0 *users.File, results []result, done []users.Revoke, now time.Time) error {
	err := users.Update(r.Path, func(f *users.File) error {
		changed := false
		for _, res := range results {
			u := f.Find(res.name)
			if u == nil {
				continue
			}
			if u.Over != res.over {
				u.Over, changed = res.over, true
			}
			if u.Reset == res.resetSpec && u.NextReset == res.oldNext && u.NextReset != res.nextReset {
				u.NextReset, changed = res.nextReset, true
			}
			for _, ra := range res.attach {
				for j := range u.Attach {
					cur := &u.Attach[j]
					if !cur.Same(ra) {
						continue
					}
					n := *cur
					n.KeyID, n.Lines, n.LinesAt, n.LinesFor = ra.KeyID, ra.Lines, ra.LinesAt, ra.LinesFor
					n.State, n.Err, n.Up, n.Down, n.LifeUp, n.LifeDown = ra.State, ra.Err, ra.Up, ra.Down, ra.LifeUp, ra.LifeDown
					n.Online, n.LastSeen, n.NeedReset = ra.Online, ra.LastSeen, ra.NeedReset
					n.Seen = cur.Seen
					if !reflect.DeepEqual(n, *cur) || now.Unix()-cur.Seen > 600 {
						n.Seen = ra.Seen
						*cur, changed = n, true
					}
				}
			}
		}
		if len(done) > 0 {
			var keep []users.Revoke
			for _, rv := range f.Revoke {
				gone := false
				for _, d := range done {
					if d == rv {
						gone = true
					}
				}
				if !gone {
					keep = append(keep, rv)
				}
			}
			f.Revoke, changed = keep, true
		}
		if !changed {
			return errNoChange
		}
		return nil
	})
	if errors.Is(err, errNoChange) {
		return nil
	}
	if err == nil {
		st := users.StatStamp(r.Path)
		r.own.Store(&st)
	}
	return err
}

var errNoChange = errors.New("no change")
