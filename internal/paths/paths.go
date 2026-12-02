// Package paths is the path logic of the agent and, once the apps call it, of PTunnel: lines of one subscription that reach the
// same exit as the same user are paths of one server (a group); the best path is the lowest ping that passed, the speed breaks
// ties; a path that stops working is replaced by the next untried one. It mirrors android/shared/.../data/Paths.kt, PathFailover.kt
// and Speeds.kt, and the tests mirror PathsTest.kt.
package paths

import (
	"math"
	"slices"
	"strings"

	"hstun/internal/pair"
	"hstun/internal/sub"
)

// Path is one line of a subscription.
type Path struct {
	ID      string // the entry's key (stable across refreshes, no secret in it)
	Name    string
	Raw     string // the share line (holds the secret: never log it)
	Group   string // pair.Code.GroupID
	Server  string
	Carrier string
	Connect []string
}

// Label tells one path from another: "ws · hel.example.org".
func (p Path) Label() string {
	return strings.Join(nonEmpty(p.Carrier, ServerHost(p.Server)), " · ")
}

// ServerHost is the host of "host:port" without brackets.
func ServerHost(server string) string {
	h := server
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i]
	}
	return strings.Trim(h, "[]")
}

func nonEmpty(s ...string) []string {
	var o []string
	for _, x := range s {
		if x != "" {
			o = append(o, x)
		}
	}
	return o
}

// FromEntry turns a subscription entry into a path.
func FromEntry(e sub.Entry) (Path, error) {
	c, err := pair.Parse(e.Raw)
	if err != nil {
		return Path{}, err
	}
	car := c.Carrier
	if car == "" {
		car = "ws"
	}
	p := Path{ID: e.Key, Name: e.Name, Raw: e.Raw, Group: e.Group, Server: c.Server, Carrier: car}
	if p.Name == "" {
		p.Name = c.Server + " " + car
	}
	for _, a := range strings.Split(c.Connect, ",") {
		if a = strings.TrimSpace(a); a != "" {
			p.Connect = append(p.Connect, a)
		}
	}
	return p, nil
}

// Group is one server of a subscription: its paths in the saved order.
type Group struct {
	Key   string
	Name  string
	Paths []Path
}

// Multi says the server has several paths.
func (g Group) Multi() bool { return len(g.Paths) > 1 }

// GroupKey is the key of the group a path belongs to ("g:<group>", or "p:<id>" for a path without a group).
func GroupKey(p Path) string {
	if p.Group == "" {
		return "p:" + p.ID
	}
	return "g:" + p.Group
}

func commonWordPrefix(a, b string) string {
	x, y := strings.Fields(a), strings.Fields(b)
	n := 0
	for n < len(x) && n < len(y) && strings.EqualFold(x[n], y[n]) {
		n++
	}
	return strings.Join(x[:n], " ")
}

// GroupName is what a server with several paths is called: the start the names share, minus dangling separators; else the first name.
func GroupName(ps []Path) string {
	first := ps[0].Name
	if len(ps) == 1 {
		return first
	}
	common := first
	for _, p := range ps[1:] {
		common = commonWordPrefix(common, p.Name)
	}
	common = strings.TrimRight(common, " -·|/:([,–—")
	if common == "" {
		return first
	}
	return common
}

// GroupPaths groups ps by GroupKey; the groups keep the order of their first path.
func GroupPaths(ps []Path) []Group {
	var order []string
	by := map[string][]Path{}
	for _, p := range ps {
		k := GroupKey(p)
		if _, ok := by[k]; !ok {
			order = append(order, k)
		}
		by[k] = append(by[k], p)
	}
	out := make([]Group, 0, len(order))
	for _, k := range order {
		out = append(out, Group{Key: k, Name: GroupName(by[k]), Paths: by[k]})
	}
	return out
}

// Ping is a path's last latency result (a TLS handshake time); OK false = it failed or was not made.
type Ping struct {
	Ms int
	OK bool
}

func pingBucket(p Ping, has bool) int {
	if !has || !p.OK {
		return math.MaxInt
	}
	return p.Ms / 10
}

func downKey(s Speed, has bool) int {
	if has && s.OK() {
		return int(math.Floor(s.Down*10 + 0.5))
	}
	return -1
}

// Rank orders paths best first: the lowest recent ping that passed (a failed or missing one ranks after every one that passed),
// pings in the same 10 ms step ordered by download speed, then by ping, then by the saved order.
func Rank(ps []Path, ping map[string]Ping, speeds map[string]Speed) []Path {
	type ix struct {
		i int
		p Path
	}
	l := make([]ix, len(ps))
	for i, p := range ps {
		l[i] = ix{i, p}
	}
	slices.SortStableFunc(l, func(a, b ix) int {
		pa, oka := ping[a.p.ID]
		pb, okb := ping[b.p.ID]
		sa, hsa := speeds[a.p.ID]
		sb, hsb := speeds[b.p.ID]
		if c := cmpInt(pingBucket(pa, oka), pingBucket(pb, okb)); c != 0 {
			return c
		}
		if c := cmpInt(-downKey(sa, hsa), -downKey(sb, hsb)); c != 0 {
			return c
		}
		ma, mb := math.MaxInt, math.MaxInt
		if oka && pa.OK {
			ma = pa.Ms
		}
		if okb && pb.OK {
			mb = pb.Ms
		}
		if c := cmpInt(ma, mb); c != 0 {
			return c
		}
		return cmpInt(a.i, b.i)
	})
	out := make([]Path, len(l))
	for i, x := range l {
		out[i] = x.p
	}
	return out
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// FindPinned returns the path the user pinned (by name, id or label), if it exists in g.
func FindPinned(g Group, pin string) (Path, bool) {
	if pin == "" {
		return Path{}, false
	}
	for _, p := range g.Paths {
		if p.ID == pin || p.Name == pin {
			return p, true
		}
	}
	for _, p := range g.Paths {
		if strings.EqualFold(p.Name, pin) || strings.EqualFold(p.Label(), pin) {
			return p, true
		}
	}
	return Path{}, false
}

// ToConnect is the path a connect to g uses: the pinned one, else the best one.
func ToConnect(g Group, pin string, ping map[string]Ping, speeds map[string]Speed) Path {
	if p, ok := FindPinned(g, pin); ok {
		return p
	}
	return Rank(g.Paths, ping, speeds)[0]
}

// IsPinned is true when pin names a path that exists in g.
func IsPinned(g Group, pin string) bool { _, ok := FindPinned(g, pin); return ok }
