package carrier

import (
	"sync"
	"time"
)

// ChunkTuning is the chunk size the chunk carrier uses, shared by every session
// of a client and read again for every new chunk, so a change applies to the
// running sessions at once (a chunk that is already numbered keeps its size).
//
//   - Shrink: x2/3 for one direction, only on size evidence (the session decides:
//     larger requests failed while smaller ones passed), at most once per
//     shrinkGap unless the evidence comes from a session dialed after the last
//     shrink (that is a new measurement, not the same outage counted again).
//   - Grow: x1.5 for every growAfter of trouble-free running of a session, up to
//     the configured size.
//   - Reset: straight back to the configured sizes after resetAfter without a
//     stuck event.
//
// Outages (connection failures, CDN errors) never touch the sizes.
type ChunkTuning struct {
	mu             sync.Mutex
	up, down       int
	maxUp, maxDown int
	minUp, minDown int

	lastTrouble time.Time // last stuck event that may have had to do with size
	lastGrow    time.Time
	lastShrink  [2]time.Time

	shrinks, grows, resets int64

	// The per-connection byte budget of chunk_reuse (see SetBudget): how many bytes,
	// counted on the wire in each direction, one TCP/TLS connection may carry before it
	// is closed instead of reused. It adapts like the sizes, on its own clocks: a
	// reused connection that is cut before its budget shrinks it, trouble-free running
	// grows it back, and a quiet period resets it.
	bud, maxBud, minBud [2]int
	budTrouble          time.Time
	budGrow             time.Time
	budShrink           [2]time.Time
	budShrinks          int64

	now func() time.Time
}

// Dir is a direction of the chunk carrier.
type Dir int

const (
	Up   Dir = iota // client to server: upstream request bodies
	Down            // server to client: downstream response budgets
)

func (d Dir) String() string {
	if d == Up {
		return "up"
	}
	return "down"
}

// Smallest sizes: the server refuses downstream budgets under 4 KB.
const (
	minTunedUp   = 2 << 10
	minTunedDown = 4 << 10
)

// Timing. Variables so tests can shorten them (SetTuningTiming).
var (
	tuneMu         sync.Mutex
	tuneGrowAfter  = 3 * time.Minute  // trouble-free running before one x1.5 step
	tuneResetAfter = 30 * time.Minute // no stuck event for this long: back to the configured sizes
	tuneShrinkGap  = 5 * time.Minute  // at most one shrink per direction in this time (see ChunkTuning)
	tuneTick       = 10 * time.Second // how often a running session calls Tick
)

func timing() (grow, reset, gap, tick time.Duration) {
	tuneMu.Lock()
	defer tuneMu.Unlock()
	return tuneGrowAfter, tuneResetAfter, tuneShrinkGap, tuneTick
}

// TuneTick is how often a running chunk session should call Tick.
func TuneTick() time.Duration { _, _, _, t := timing(); return t }

// SetTuningTiming changes the tuning timing and returns a function that
// restores it. It exists for tests.
func SetTuningTiming(growAfter, resetAfter, shrinkGap, tick time.Duration) (restore func()) {
	tuneMu.Lock()
	defer tuneMu.Unlock()
	g, r, s, k := tuneGrowAfter, tuneResetAfter, tuneShrinkGap, tuneTick
	tuneGrowAfter, tuneResetAfter, tuneShrinkGap, tuneTick = growAfter, resetAfter, shrinkGap, tick
	return func() {
		tuneMu.Lock()
		defer tuneMu.Unlock()
		tuneGrowAfter, tuneResetAfter, tuneShrinkGap, tuneTick = g, r, s, k
	}
}

// NewChunkTuning starts at the configured sizes, which are also the ceiling.
func NewChunkTuning(up, down int) *ChunkTuning {
	t := &ChunkTuning{up: up, down: down, maxUp: up, maxDown: down, minUp: min(up, minTunedUp), minDown: min(down, minTunedDown), now: time.Now}
	t.lastTrouble = t.now()
	t.budTrouble = t.lastTrouble
	return t
}

// Smallest per-connection budgets: below them hardly a second request fits, so
// reuse is off in practice.
const (
	minBudgetUp   = 4 << 10
	minBudgetDown = 8 << 10
)

// SetBudget sets the configured per-connection budgets (also the ceiling), once:
// a later call with a tuning that already has budgets does nothing, so every
// session of a client can call it.
func (t *ChunkTuning) SetBudget(up, down int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.maxBud[Up] != 0 {
		return
	}
	t.bud = [2]int{up, down}
	t.maxBud = t.bud
	t.minBud = [2]int{min(up, minBudgetUp), min(down, minBudgetDown)}
}

// Budget returns the per-connection budgets to use now (0, 0 before SetBudget).
func (t *ChunkTuning) Budget() (up, down int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bud[Up], t.bud[Down]
}

// budgetShrinkGap is the shrink gap of the budgets. It is shorter than the one of
// the sizes: budget evidence needs fresh connections passing while reused ones are
// cut, which an outage does not produce, so one outage cannot be counted twice.
const budgetShrinkGap = 30 * time.Second

// ShrinkBudget takes a third off the per-connection budget of one direction, with
// the gap rule of Shrink (budgetShrinkGap), and at least down to limit when limit
// is above 0 (what a cut connection was seen to carry before it was cut: the path
// let that much through). It reports whether it shrank.
func (t *ChunkTuning) ShrinkBudget(d Dir, born time.Time, limit int) bool {
	gap := budgetShrinkGap
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.budTrouble = now
	last := t.budShrink[d]
	if !last.IsZero() && now.Sub(last) < gap && !born.After(last) {
		return false
	}
	if t.bud[d] <= t.minBud[d] {
		return false
	}
	v := t.bud[d] * 2 / 3
	if limit > 0 {
		v = min(v, limit)
	}
	t.bud[d] = max(t.minBud[d], v)
	t.budShrink[d] = now
	t.budShrinks++
	return true
}

// tickBudget is Tick for the budgets; the caller holds mu.
func (t *ChunkTuning) tickBudget(now, born time.Time, growAfter, resetAfter time.Duration) {
	if t.bud == t.maxBud {
		return
	}
	if now.Sub(t.budTrouble) >= resetAfter {
		t.bud = t.maxBud
		t.budGrow = now
		return
	}
	from := t.budTrouble
	if t.budGrow.After(from) {
		from = t.budGrow
	}
	if born.After(from) {
		from = born
	}
	if now.Sub(from) < growAfter {
		return
	}
	for d := range t.bud {
		t.bud[d] = min(t.maxBud[d], t.bud[d]*3/2+1)
	}
	t.budGrow = now
}

// Sizes returns the upstream body size and downstream payload budget to use now.
func (t *ChunkTuning) Sizes() (up, down int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.up, t.down
}

// Trouble records a stuck session whose cause may have been the size (not a
// plain outage): it restarts the grow and reset clocks.
func (t *ChunkTuning) Trouble() {
	t.mu.Lock()
	t.lastTrouble = t.now()
	t.mu.Unlock()
}

// Shrink takes a third off one direction, unless that direction shrank less than
// shrinkGap ago and the session that asks (dialed at born) was already running
// then. It counts as trouble either way and reports whether it shrank.
func (t *ChunkTuning) Shrink(d Dir, born time.Time) bool {
	_, _, gap, _ := timing()
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.lastTrouble = now
	last := t.lastShrink[d]
	if !last.IsZero() && now.Sub(last) < gap && !born.After(last) {
		return false
	}
	v, floor := &t.up, t.minUp
	if d == Down {
		v, floor = &t.down, t.minDown
	}
	if *v <= floor {
		return false
	}
	old := *v
	*v = max(floor, *v*2/3)
	t.lastShrink[d] = now
	t.shrinks++
	// A chunk of the old size was cut on a fresh connection, so the path cuts
	// connections below about that many bytes: no connection may carry more.
	if t.maxBud[d] != 0 && t.bud[d] > old {
		t.bud[d] = max(t.minBud[d], old)
		t.budTrouble = now
		t.budShrinks++
	}
	return true
}

// Tick is called now and then by every running session (born = when it was
// dialed). After growAfter of trouble-free running of that session it grows both
// sizes by half (once per growAfter for the whole client, whatever the number of
// sessions); after resetAfter without trouble it goes straight back to the
// configured sizes.
func (t *ChunkTuning) Tick(born time.Time) {
	growAfter, resetAfter, _, _ := timing()
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.tickBudget(now, born, growAfter, resetAfter)
	if t.up == t.maxUp && t.down == t.maxDown {
		return
	}
	if now.Sub(t.lastTrouble) >= resetAfter {
		t.up, t.down = t.maxUp, t.maxDown
		t.resets++
		t.lastGrow = now
		return
	}
	from := t.lastTrouble
	if t.lastGrow.After(from) {
		from = t.lastGrow
	}
	if born.After(from) {
		from = born
	}
	if now.Sub(from) < growAfter {
		return
	}
	t.up = min(t.maxUp, t.up*3/2+1)
	t.down = min(t.maxDown, t.down*3/2+1)
	t.lastGrow = now
	t.grows++
}

// TuningStats is what /stats shows about the chunk sizes.
type TuningStats struct {
	Up      int   `json:"up"`
	Down    int   `json:"down"`
	MaxUp   int   `json:"configured_up"`
	MaxDown int   `json:"configured_down"`
	Shrinks int64 `json:"shrinks"`
	Grows   int64 `json:"grows"`
	Resets  int64 `json:"resets"`
	// Per-connection budgets of chunk_reuse (0 when reuse is off).
	BudgetUp      int   `json:"conn_budget_up,omitempty"`
	BudgetDown    int   `json:"conn_budget_down,omitempty"`
	BudgetShrinks int64 `json:"conn_budget_shrinks,omitempty"`
}

// Stats returns the current and configured sizes and the counters.
func (t *ChunkTuning) Stats() TuningStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return TuningStats{Up: t.up, Down: t.down, MaxUp: t.maxUp, MaxDown: t.maxDown, Shrinks: t.shrinks, Grows: t.grows, Resets: t.resets,
		BudgetUp: t.bud[Up], BudgetDown: t.bud[Down], BudgetShrinks: t.budShrinks}
}

// Session end reasons, in /stats and the "session ended" log line.
const (
	EndStuckUp      = "stuck-up"       // an upstream chunk could not pass
	EndStuckPoll    = "stuck-poll"     // downstream polls kept failing
	EndClosedByPeer = "closed-by-peer" // the server ended or no longer knows the session
	EndClosed       = "closed"         // the carrier connection closed (peer gone, network)
	EndKeepalive    = "keepalive"      // nothing received for too long (the mux gave up)
	EndRotated      = "rotated"        // replaced on purpose (session_age)
	EndCarrier      = "carrier-switch" // carrier = "auto" moved to another carrier
	EndStopped      = "stopped"        // the client is stopping
	EndDialFailed   = "dial-failed"    // no session came up
)

// Causes of a stuck chunk session.
const (
	CauseSize       = "size"       // large requests timed out while a small one passed: the sizes shrink
	CauseConnection = "connection" // connection failures or CDN errors: an outage, the sizes stay
	CauseUnclear    = "unclear"    // neither: the sizes stay, growth waits
)

// EndInfo says why a carrier session ended.
type EndInfo struct {
	Reason string `json:"reason"`
	Cause  string `json:"cause,omitempty"`
	Shrunk bool   `json:"shrunk,omitempty"`
}

// Ender is implemented by carrier connections that know why they ended.
type Ender interface {
	EndInfo(wait time.Duration) EndInfo
}
