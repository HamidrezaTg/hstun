package paths

import "time"

const (
	// RaceMax is how many paths a connect races at most.
	RaceMax = 3
	// RaceStagger is the delay between the starts of the racers (happy eyeballs): a later one starts only when nobody has won yet.
	RaceStagger = 250 * time.Millisecond
	// BestTTL is how long the path remembered for a network is trusted.
	BestTTL = 30 * 24 * time.Hour
	// BestKeep is how many networks are remembered.
	BestKeep = 8
)

// Best is the path that worked well on one network.
type Best struct {
	Path string `json:"path"`         // the path id (a subscription key, no secret)
	At   int64  `json:"at"`           // unix ms
	Ms   int    `json:"ms,omitempty"` // connect plus soak time when it won
}

// BestMap is the remembered path per network id.
type BestMap map[string]Best

// Remember stores id as the path that worked on network net, and drops the oldest networks past BestKeep.
func (m BestMap) Remember(net, id string, ms int, now int64) {
	if net == "" || id == "" {
		return
	}
	m[net] = Best{Path: id, At: now, Ms: ms}
	for len(m) > BestKeep {
		oldest, at := "", int64(0)
		for k, v := range m {
			if oldest == "" || v.At < at {
				oldest, at = k, v.At
			}
		}
		delete(m, oldest)
	}
}

// Forget drops the memory of network net when it names path id (the path stopped working there).
func (m BestMap) Forget(net, id string) {
	if b, ok := m[net]; ok && b.Path == id {
		delete(m, net)
	}
}

// Get is the path remembered for net, if it is not older than BestTTL.
func (m BestMap) Get(net string, now int64) (string, bool) {
	b, ok := m[net]
	if !ok || b.Path == "" || now-b.At > BestTTL.Milliseconds() || b.At > now+int64(24*time.Hour/time.Millisecond) {
		return "", false
	}
	return b.Path, true
}

// Candidates are the paths a connect to g races, best first, at most max (RaceMax when max <= 0). A pinned path is alone: it is
// not raced. Otherwise: the ranking (Rank), with the path remembered for this network (last, "" = none) moved to the front unless
// its latest ping failed; paths whose ping failed are left out while at least one passed. exclude lists ids not to use (the ones
// a failover already tried).
func Candidates(g Group, pin string, ping map[string]Ping, speeds map[string]Speed, last string, exclude map[string]bool, max int) []Path {
	if max <= 0 {
		max = RaceMax
	}
	if p, ok := FindPinned(g, pin); ok {
		return []Path{p}
	}
	var pool []Path
	for _, p := range g.Paths {
		if !exclude[p.ID] {
			pool = append(pool, p)
		}
	}
	if len(pool) == 0 {
		return nil
	}
	ranked := Rank(pool, ping, speeds)
	passed := 0
	for _, p := range ranked {
		if g, ok := ping[p.ID]; !ok || g.OK {
			passed++
		}
	}
	var order []Path
	for _, p := range ranked {
		if g, ok := ping[p.ID]; passed > 0 && ok && !g.OK {
			continue // failed its ping: not a candidate while others passed (also when it is the remembered one)
		}
		order = append(order, p)
	}
	for i, p := range order {
		if p.ID == last && i > 0 {
			copy(order[1:i+1], order[:i])
			order[0] = p
			break
		}
	}
	if len(order) > max {
		order = order[:max]
	}
	return order
}
