package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrOverQuota is why a user is refused: its data quota for the period is used up.
var ErrOverQuota = errors.New("user data quota used up")

// ErrPolicyInvalid refuses a user whose users.tsv row has a quota or expiry that is not a number; ErrPolicyUnavailable refuses every
// user while users_file exists but cannot be read (the quotas could not be enforced).
var (
	ErrPolicyInvalid     = errors.New("users file: this user's quota or expiry column is not a number")
	ErrPolicyUnavailable = errors.New("users file unreadable")
)

type pair struct{ up, down atomic.Uint64 }

// entry is the counters of one key or user. up and down since the beginning
// (or since the state file was started), pup and pdown in the current period.
type entry struct {
	up, down, pup, pdown atomic.Uint64
	lastSeen             atomic.Int64
	sessions             atomic.Int32

	mu          sync.Mutex // the maps and the period bookkeeping
	byCarrier   map[string]*pair
	byListener  map[string]*pair
	windowStart int64 // start of the quota window the period counters belong to (0 = none)
	periodStart int64 // when the period counters began (window start, reset mark, or first use)
	resetMark   int64 // the policy's ResetMark already applied
}

// Meter counts bytes per user (key) and answers quota questions.
type Meter struct {
	pol  *Policies
	path string
	now  func() time.Time

	mu    sync.Mutex
	items map[string]*entry
}

// New makes a meter. policies may be nil (no quotas); path is the state file ("" = memory only).
// A state file that cannot be parsed is kept as path+".bad" and the counters start again; the error is returned with a usable meter.
func New(policies *Policies, path string) (*Meter, error) {
	if policies == nil {
		policies = NewPolicies("")
	}
	m := &Meter{pol: policies, path: path, now: time.Now, items: map[string]*entry{}}
	if path == "" {
		return m, nil
	}
	if err := m.load(); err != nil {
		return m, err
	}
	return m, nil
}

// SetClock replaces the time source (tests).
func (m *Meter) SetClock(now func() time.Time) { m.now = now; m.pol.now = now }

func (m *Meter) get(key string) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.items[key]
	if e == nil {
		e = &entry{byCarrier: map[string]*pair{}, byListener: map[string]*pair{}}
		m.items[key] = e
	}
	return e
}

// Tally counts one session's bytes. Close it when the session ends.
type Tally struct {
	e                 *entry
	carrier, listener *pair
	closed            atomic.Bool
}

// Session starts counting for a key; key is the limit key ("u" + user id, or "k" + key id).
func (m *Meter) Session(key, carrier, listener string) *Tally {
	e := m.get(key)
	e.sessions.Add(1)
	e.lastSeen.Store(m.now().Unix())
	e.mu.Lock()
	defer e.mu.Unlock()
	pr := func(mm map[string]*pair, k string) *pair {
		p := mm[k]
		if p == nil {
			p = &pair{}
			mm[k] = p
		}
		return p
	}
	return &Tally{e: e, carrier: pr(e.byCarrier, carrier), listener: pr(e.byListener, listener)}
}

// Add counts bytes received from (up) and sent to (down) the peer.
func (t *Tally) Add(up, down uint64) {
	if up > 0 {
		t.e.up.Add(up)
		t.e.pup.Add(up)
		t.carrier.up.Add(up)
		t.listener.up.Add(up)
	}
	if down > 0 {
		t.e.down.Add(down)
		t.e.pdown.Add(down)
		t.carrier.down.Add(down)
		t.listener.down.Add(down)
	}
}

// Close ends the session.
func (t *Tally) Close() {
	if t.closed.CompareAndSwap(false, true) {
		t.e.sessions.Add(-1)
	}
}

type countConn struct {
	net.Conn
	t *Tally
}

func (c countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.t.Add(uint64(n), 0)
	}
	return n, err
}

func (c countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.t.Add(0, uint64(n))
	}
	return n, err
}

// Wrap counts the bytes of a carrier connection into t. Closing the conn closes the tally.
func Wrap(c net.Conn, t *Tally) net.Conn { return &closeConn{countConn{c, t}} }

type closeConn struct{ countConn }

func (c *closeConn) Close() error { c.t.Close(); return c.Conn.Close() }

// roll brings the period counters of e up to date with the policy at time now.
func (m *Meter) roll(e *entry, p Policy, ok bool, now time.Time) (start, end time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var ws time.Time
	if ok {
		ws, end = Window(p.Period, p.Anchor, now)
	}
	zero := func() { e.pup.Store(0); e.pdown.Store(0) }
	if ok && p.ResetMark > e.resetMark {
		zero()
		e.resetMark, e.periodStart = p.ResetMark, p.ResetMark
		e.windowStart = ws.Unix()
		if ws.IsZero() {
			e.windowStart = 0
		}
	}
	if !ws.IsZero() && ws.Unix() != e.windowStart {
		if e.windowStart != 0 {
			zero()
		}
		e.windowStart = ws.Unix()
		e.periodStart = ws.Unix()
	}
	if ws.IsZero() && e.windowStart != 0 { // the period was switched off: counting goes on from now
		e.windowStart = 0
	}
	if e.periodStart == 0 {
		e.periodStart = now.Unix()
	}
	start = time.Unix(e.periodStart, 0).UTC()
	if !ws.IsZero() && p.ResetMark > ws.Unix() {
		start = time.Unix(p.ResetMark, 0).UTC()
	}
	return start, end
}

// Check refuses a user whose quota is used up (ErrOverQuota). Users without a policy or quota pass.
func (m *Meter) Check(id string) error {
	if err := m.pol.Unavailable(); err != nil {
		return fmt.Errorf("%w: %v", ErrPolicyUnavailable, err)
	}
	p, ok := m.pol.Get(id)
	if ok && p.Bad {
		return ErrPolicyInvalid
	}
	if !ok || p.Quota == 0 {
		return nil
	}
	e := m.get("u" + id)
	m.roll(e, p, ok, m.now())
	if e.pup.Load()+e.pdown.Load() >= p.Quota {
		return ErrOverQuota
	}
	return nil
}

// Policies is the users file the meter enforces.
func (m *Meter) Policies() *Policies { return m.pol }

// ExpiryOverride returns the expiry users.tsv sets for the user in place of the one inside its key.
func (m *Meter) ExpiryOverride(id string) (int64, bool) {
	p, ok := m.pol.Get(id)
	if !ok || !p.ExpiresSet {
		return 0, false
	}
	return p.Expires, true
}

// UserReport is one user's usage as /usage and "hstun usage" print it.
// Up, Down and Total are the current period (what counts against the quota).
type UserReport struct {
	ID          string                `json:"id"`
	Name        string                `json:"name,omitempty"`
	Up          uint64                `json:"up"`
	Down        uint64                `json:"down"`
	Total       uint64                `json:"total"`
	Quota       uint64                `json:"quota"`
	Reset       string                `json:"reset,omitempty"`
	PeriodStart int64                 `json:"period_start"`
	PeriodEnd   int64                 `json:"period_end,omitempty"`
	Expires     int64                 `json:"expires,omitempty"`
	LastSeen    int64                 `json:"last_seen,omitempty"`
	Sessions    int                   `json:"sessions"`
	OverQuota   bool                  `json:"over_quota"`
	LifetimeUp  uint64                `json:"lifetime_up"`
	LifetimeDn  uint64                `json:"lifetime_down"`
	ByCarrier   map[string]PairReport `json:"by_carrier,omitempty"`
	ByListener  map[string]PairReport `json:"by_listener,omitempty"`
}

// PairReport is an up/down byte pair.
type PairReport struct {
	Up   uint64 `json:"up"`
	Down uint64 `json:"down"`
}

func pairs(m map[string]*pair) map[string]PairReport {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]PairReport, len(m))
	for k, p := range m {
		out[k] = PairReport{p.up.Load(), p.down.Load()}
	}
	return out
}

// Report lists every user (and static key) the meter knows or the policy file names, sorted by id.
func (m *Meter) Report() []UserReport {
	now := m.now()
	pols := m.pol.All()
	m.mu.Lock()
	keys := make([]string, 0, len(m.items))
	for k := range m.items {
		keys = append(keys, k)
	}
	m.mu.Unlock()
	seen := map[string]bool{}
	var out []UserReport
	add := func(key string) {
		seen[key] = true
		id := strings.TrimPrefix(key, "u")
		p, ok := pols[id]
		if !strings.HasPrefix(key, "u") {
			ok = false
		}
		e := m.get(key)
		start, end := m.roll(e, p, ok, now)
		r := UserReport{ID: key, Name: p.Name, Up: e.pup.Load(), Down: e.pdown.Load(), Quota: p.Quota, Reset: p.Period,
			PeriodStart: start.Unix(), LastSeen: e.lastSeen.Load(), Sessions: int(e.sessions.Load()),
			LifetimeUp: e.up.Load(), LifetimeDn: e.down.Load()}
		r.Total = r.Up + r.Down
		if strings.HasPrefix(key, "u") {
			r.ID = id
		}
		if !end.IsZero() {
			r.PeriodEnd = end.Unix()
		}
		if p.ExpiresSet {
			r.Expires = p.Expires
		}
		r.OverQuota = p.Quota > 0 && r.Total >= p.Quota
		e.mu.Lock()
		r.ByCarrier, r.ByListener = pairs(e.byCarrier), pairs(e.byListener)
		e.mu.Unlock()
		out = append(out, r)
	}
	for _, k := range keys {
		add(k)
	}
	for id, p := range pols {
		if !seen["u"+id] && (p.Quota > 0 || p.Name != "") {
			add("u" + id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ---- persistence ----

type fileEntry struct {
	Up          uint64                `json:"up"`
	Down        uint64                `json:"down"`
	PUp         uint64                `json:"period_up"`
	PDown       uint64                `json:"period_down"`
	WindowStart int64                 `json:"window_start,omitempty"`
	PeriodStart int64                 `json:"period_start,omitempty"`
	ResetMark   int64                 `json:"reset_mark,omitempty"`
	LastSeen    int64                 `json:"last_seen,omitempty"`
	ByCarrier   map[string]PairReport `json:"by_carrier,omitempty"`
	ByListener  map[string]PairReport `json:"by_listener,omitempty"`
}

type fileState struct {
	Version int                  `json:"version"`
	Saved   int64                `json:"saved"`
	Users   map[string]fileEntry `json:"users"`
}

func (m *Meter) load() error {
	b, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var st fileState
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil {
		_ = os.Rename(m.path, m.path+".bad")
		return fmt.Errorf("%s: %w (kept as %s.bad; counting starts again)", m.path, err, m.path)
	}
	for k, fe := range st.Users {
		e := m.get(k)
		e.up.Store(fe.Up)
		e.down.Store(fe.Down)
		e.pup.Store(fe.PUp)
		e.pdown.Store(fe.PDown)
		e.lastSeen.Store(fe.LastSeen)
		e.windowStart, e.periodStart, e.resetMark = fe.WindowStart, fe.PeriodStart, fe.ResetMark
		for c, p := range fe.ByCarrier {
			q := &pair{}
			q.up.Store(p.Up)
			q.down.Store(p.Down)
			e.byCarrier[c] = q
		}
		for c, p := range fe.ByListener {
			q := &pair{}
			q.up.Store(p.Up)
			q.down.Store(p.Down)
			e.byListener[c] = q
		}
	}
	return nil
}

// Save writes the state file: a temporary file in the same directory (mode
// 0600), synced, then renamed over the old one.
func (m *Meter) Save() error {
	if m.path == "" {
		return nil
	}
	st := fileState{Version: 1, Saved: m.now().Unix(), Users: map[string]fileEntry{}}
	m.mu.Lock()
	for k, e := range m.items {
		e.mu.Lock()
		st.Users[k] = fileEntry{Up: e.up.Load(), Down: e.down.Load(), PUp: e.pup.Load(), PDown: e.pdown.Load(),
			WindowStart: e.windowStart, PeriodStart: e.periodStart, ResetMark: e.resetMark, LastSeen: e.lastSeen.Load(),
			ByCarrier: pairs(e.byCarrier), ByListener: pairs(e.byListener)}
		e.mu.Unlock()
	}
	m.mu.Unlock()
	b, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.path), ".usage-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

// Run saves every interval until stop is closed, and once more at the end.
func (m *Meter) Run(stop <-chan struct{}, every time.Duration, onErr func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-stop:
			if err := m.Save(); err != nil && onErr != nil {
				onErr(err)
			}
			return
		case <-t.C:
			if err := m.Save(); err != nil && onErr != nil {
				onErr(err)
			}
		}
	}
}
