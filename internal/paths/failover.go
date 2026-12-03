package paths

// Phase is the state of the tunnel on one path.
type Phase int

const (
	Stopped Phase = iota
	Starting
	Connecting // no session now (never up, or lost)
	Connected
	Failed // the first connect failed
)

const (
	// GraceMS is how long a path may have no session before the next one is tried.
	GraceMS = 15_000
	// RestartWindowMS is how long after a switch the stop and start the restart causes are not taken for the user stopping.
	RestartWindowMS = 20_000
)

// Failover moves a server to the next best path of its group when the path in use does not work: the first connect fails, or the
// session dropped and did not come back within GraceMS. A pinned group is left alone, and so is one with a single path. Each path is
// tried once per outage; when all were tried it stays quiet until a path connects or Reset. Mirrors PathFailover.kt.
type Failover struct {
	key       string
	tried     []string
	downSince int64
	switched  int64
	exhausted bool
	// Last says why the last switch was made (for /stats).
	Last string
}

// NewFailover returns a Failover with nothing tried.
func NewFailover() *Failover { f := &Failover{}; f.Reset(); return f }

// Reset forgets what was tried.
func (f *Failover) Reset() {
	f.key, f.tried, f.downSince, f.switched, f.exhausted = "", nil, -1, -1, false
}

func (f *Failover) has(id string) bool {
	for _, t := range f.tried {
		if t == id {
			return true
		}
	}
	return false
}

func (f *Failover) add(id string) {
	if !f.has(id) {
		f.tried = append(f.tried, id)
	}
}

// Decide is the path to switch to for the tunnel state (phase, current path id; "" = none), or nil. now is a monotonic clock in ms.
func (f *Failover) Decide(phase Phase, cur string, g Group, pin string, ping map[string]Ping, speeds map[string]Speed, now int64) *Path {
	var curPath *Path
	for i := range g.Paths {
		if g.Paths[i].ID == cur {
			curPath = &g.Paths[i]
		}
	}
	if curPath == nil || phase == Stopped {
		if f.switched >= 0 && now-f.switched < RestartWindowMS {
			return nil
		}
		f.Reset()
		return nil
	}
	if len(g.Paths) < 2 || IsPinned(g, pin) {
		f.Reset()
		return nil
	}
	if f.key != g.Key {
		f.Reset()
		f.key = g.Key
	}
	f.add(cur)
	switch phase {
	case Connected:
		f.downSince, f.exhausted = -1, false
		f.tried = []string{cur}
	case Starting, Connecting:
		if f.downSince < 0 {
			f.downSince = now
		}
		if now-f.downSince >= GraceMS {
			return f.pick(g, *curPath, ping, speeds, now, "no session for 15 s")
		}
	case Failed:
		return f.pick(g, *curPath, ping, speeds, now, "connect failed")
	}
	return nil
}

func (f *Failover) pick(g Group, cur Path, ping map[string]Ping, speeds map[string]Speed, now int64, why string) *Path {
	if f.exhausted {
		return nil
	}
	var cand []Path
	for _, p := range g.Paths {
		if !f.has(p.ID) && p.ID != cur.ID {
			cand = append(cand, p)
		}
	}
	if len(cand) == 0 {
		f.exhausted = true
		return nil
	}
	next := Rank(cand, ping, speeds)[0]
	f.add(next.ID)
	f.switched, f.downSince = now, -1
	f.Last = why
	return &next
}

// Tried is a copy of the ids tried in this outage (the one in use included).
func (f *Failover) Tried() map[string]bool {
	m := make(map[string]bool, len(f.tried))
	for _, id := range f.tried {
		m[id] = true
	}
	return m
}
