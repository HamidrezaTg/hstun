package diag

import (
	"time"

	"hstun/internal/paths"
)

// Status is what the tracker is fed with: the tunnel's phase on the path in use. Key is that path's report key ("" = none, or its
// subscription takes no reports: nothing is counted).
type Status struct {
	Phase     paths.Phase
	PathID    string // changes when the path changes
	Key       string
	BytesDown int64
	BytesUp   int64
	Err       string
	Net       string // the network id (never reported)
	Info      NetInfo
}

// Tracker counts connects, failures, drops and connected time of the path in use (DiagTracker.kt). Not safe for concurrent use.
type Tracker struct {
	id               string
	key              string
	connected        bool
	since            time.Duration
	lastDown, lastUp int64
	baseDown, baseUp int64
	attemptSince     time.Duration
	failCounted      bool
	lastPhase        paths.Phase
}

// NewTracker returns a tracker with nothing counted.
func NewTracker() *Tracker { t := &Tracker{}; t.Reset(); return t }

// Reset forgets the running state.
func (t *Tracker) Reset() {
	t.id, t.key, t.connected, t.attemptSince, t.failCounted, t.lastPhase = "", "", false, -1, false, paths.Stopped
}

func (t *Tracker) end(l *Ledger, key string, now time.Duration, wallMs int64) {
	if t.connected && key != "" {
		secs := int64((now - t.since) / time.Second)
		d, u := max(0, t.lastDown-t.baseDown), max(0, t.lastUp-t.baseUp)
		l.WithPath(key, wallMs, func(c *PathCounters) { c.ConnectedS += secs; c.BytesDown += d; c.BytesUp += u })
	}
	t.connected = false
}

// OnStatus is fed with every status; now is a monotonic clock, wallMs the wall clock in unix ms.
func (t *Tracker) OnStatus(l *Ledger, st Status, now time.Duration, wallMs int64) {
	if st.PathID != t.id {
		t.end(l, t.key, now, wallMs) // a switch to another path
		t.id, t.key = st.PathID, st.Key
		t.attemptSince, t.failCounted = -1, false
	}
	t.key = st.Key
	before := t.lastPhase
	t.lastPhase = st.Phase
	key := st.Key
	if key == "" {
		return
	}
	if st.Phase == paths.Starting && before != paths.Starting { // a new start is a new attempt
		t.attemptSince, t.failCounted = now, false
	}
	switch st.Phase {
	case paths.Connected:
		t.lastDown, t.lastUp = st.BytesDown, st.BytesUp
		t.attemptSince, t.failCounted = -1, false
		if !t.connected {
			t.connected, t.since, t.baseDown, t.baseUp = true, now, st.BytesDown, st.BytesUp
			l.WithPath(key, wallMs, func(c *PathCounters) { c.Connects++ })
			l.WithNet(st.Net, st.Info, key)
		}
	case paths.Starting, paths.Connecting:
		if t.connected { // the session was lost while in use
			t.end(l, key, now, wallMs)
			l.WithPath(key, wallMs, func(c *PathCounters) { c.Drops++ })
		}
		if t.attemptSince < 0 {
			t.attemptSince = now
		}
		if !t.failCounted && now-t.attemptSince >= FailingAfter {
			t.failCounted = true
			l.WithPath(key, wallMs, func(c *PathCounters) { c.Fails++; c.Errors["timeout"]++ })
		}
	case paths.Failed:
		if !t.failCounted {
			t.end(l, key, now, wallMs)
			t.failCounted = true
			kind := ClassifyError(st.Err)
			l.WithPath(key, wallMs, func(c *PathCounters) { c.Fails++; c.Errors[kind]++ })
		}
	case paths.Stopped:
		t.end(l, key, now, wallMs)
		t.attemptSince, t.failCounted = -1, false
	}
}
