package paths

import (
	"reflect"
	"testing"
)

func mk(id, name, carrier, group, server string) Path {
	return Path{ID: id, Name: name, Carrier: carrier, Group: group, Server: server}
}

var (
	ws    = mk("ws", "Helsinki · ws direct", "ws", "g", "hel.example:443")
	httpP = mk("http", "Helsinki · http direct", "http", "g", "hel.example:443")
	cf    = mk("cf", "Helsinki · chunk CF", "chunk", "g", "cf.example:443")
	other = mk("o", "Jery", "ws", "h2", "jery.example:443")
)

func ids(ps []Path) []string {
	o := []string{}
	for _, p := range ps {
		o = append(o, p.ID)
	}
	return o
}

func lat(kv ...any) map[string]Ping {
	m := map[string]Ping{}
	for i := 0; i < len(kv); i += 2 {
		if v, ok := kv[i+1].(int); ok {
			m[kv[i].(string)] = Ping{Ms: v, OK: true}
		} else {
			m[kv[i].(string)] = Ping{}
		}
	}
	return m
}

func sp(down float64, at int64) Speed { return Speed{Down: down, Up: 1, Ms: 50, At: at} }

func TestGroupsPathsOfOneServer(t *testing.T) {
	g := GroupPaths([]Path{ws, other, httpP, cf})
	if len(g) != 2 || g[0].Name != "Helsinki" || g[1].Name != "Jery" {
		t.Fatalf("%+v", g)
	}
	if !reflect.DeepEqual(ids(g[0].Paths), []string{"ws", "http", "cf"}) || !g[0].Multi() || g[1].Multi() {
		t.Fatal(ids(g[0].Paths))
	}
	a, b := ws, httpP
	a.Group, b.Group = "", ""
	if len(GroupPaths([]Path{a, b})) != 2 {
		t.Fatal("no group = alone")
	}
	a.ID = "x"
	if GroupKey(a) != "p:x" {
		t.Fatal(GroupKey(a))
	}
	if ws.Label() != "ws · hel.example" || cf.Label() != "chunk · cf.example" {
		t.Fatal(ws.Label(), cf.Label())
	}
}

func TestGroupName(t *testing.T) {
	if n := GroupName([]Path{ws, httpP, cf}); n != "Helsinki" {
		t.Fatal(n)
	}
	if n := GroupName([]Path{other}); n != "Jery" {
		t.Fatal(n)
	}
	x, y := ws, httpP
	x.Name, y.Name = "A", "B"
	if n := GroupName([]Path{x, y}); n != "A" {
		t.Fatal(n)
	}
}

func TestRank(t *testing.T) {
	g := []Path{ws, httpP, cf}
	cases := []struct {
		name  string
		in    []Path
		ping  map[string]Ping
		speed map[string]Speed
		want  []string
	}{
		{"lowest ping", g, lat("ws", 120, "http", 40, "cf", 300), nil, []string{"http", "ws", "cf"}},
		{"failed or missing last", g, lat("ws", nil, "cf", 500), nil, []string{"cf", "ws", "http"}},
		{"same 10 ms step: speed wins", []Path{ws, cf}, lat("ws", 41, "cf", 48), map[string]Speed{"cf": sp(30, 0), "ws": sp(5, 0)}, []string{"cf", "ws"}},
		{"same step, no speed: ping", []Path{ws, cf}, lat("ws", 41, "cf", 48), nil, []string{"ws", "cf"}},
		{"nothing: saved order", g, nil, nil, []string{"ws", "http", "cf"}},
	}
	for _, c := range cases {
		if got := ids(Rank(c.in, c.ping, c.speed)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v want %v", c.name, got, c.want)
		}
	}
}

func TestPinned(t *testing.T) {
	g := GroupPaths([]Path{ws, other, httpP, cf})[0]
	l := lat("ws", 120, "http", 40, "cf", 300)
	if ToConnect(g, "", l, nil).ID != "http" || ToConnect(g, "cf", l, nil).ID != "cf" || ToConnect(g, "deleted", l, nil).ID != "http" {
		t.Fatal("ToConnect")
	}
	if ToConnect(g, "Helsinki · chunk CF", l, nil).ID != "cf" || ToConnect(g, "chunk · cf.example", l, nil).ID != "cf" {
		t.Fatal("pin by name or label")
	}
	if !IsPinned(g, "cf") || IsPinned(g, "deleted") || IsPinned(g, "") {
		t.Fatal("IsPinned")
	}
}

func TestSpeedCandidates(t *testing.T) {
	const h = 3_600_000
	now := int64(100 * h)
	l := lat("ws", 100, "http", 30, "cf", 60, "o", 10, "dead", nil)
	list := []Path{ws, httpP, cf, other, mk("dead", "Dead", "ws", "d", "d:1")}
	cases := []struct {
		name   string
		speeds map[string]Speed
		n      int
		force  bool
		want   []string
	}{
		{"two lowest, dead never", nil, 2, false, []string{"o", "http"}},
		{"all that answered", nil, 20, false, []string{"o", "http", "cf", "ws"}},
		{"fresh skipped (still takes a place), old measured again", map[string]Speed{"o": sp(10, now-47*h), "http": sp(10, now-49*h)}, 2, false, []string{"http"}},
		{"force", map[string]Speed{"o": sp(10, now-47*h), "http": sp(10, now-49*h)}, 2, true, []string{"o", "http"}},
	}
	for _, c := range cases {
		if got := ids(SpeedCandidates(list, l, c.speeds, c.n, now, c.force)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v want %v", c.name, got, c.want)
		}
	}
	if len(SpeedCandidates(list, nil, nil, 5, now, false)) != 0 {
		t.Fatal("no pings, no tests")
	}
	if FreshFor.Hours() != 48 {
		t.Fatal("48 h")
	}
}

// ---- failover (mirrors the PathFailover tests) ----

var fl = lat("ws", 50, "http", 40, "cf", 300)

func grp(ps ...Path) Group { return GroupPaths(ps)[0] }

func dec(f *Failover, ph Phase, cur string, now int64, pin string, g Group) string {
	if p := f.Decide(ph, cur, g, pin, fl, nil, now); p != nil {
		return p.ID
	}
	return ""
}

func TestFailedFirstConnect(t *testing.T) {
	f, g := NewFailover(), grp(ws, httpP, cf)
	for _, s := range []struct {
		ph   Phase
		cur  string
		now  int64
		want string
	}{
		{Starting, "http", 0, ""}, {Failed, "http", 100, "ws"}, {Failed, "ws", 200, "cf"}, {Failed, "cf", 300, ""}, {Failed, "cf", 400, ""},
	} {
		if got := dec(f, s.ph, s.cur, s.now, "", g); got != s.want {
			t.Fatalf("%+v: %q", s, got)
		}
	}
}

func TestSessionLostFor15s(t *testing.T) {
	f, g := NewFailover(), grp(ws, httpP, cf)
	steps := []struct {
		ph   Phase
		cur  string
		now  int64
		want string
	}{
		{Connected, "http", 0, ""}, {Connecting, "http", 1000, ""}, {Connecting, "http", 1000 + GraceMS - 1, ""},
		{Connecting, "http", 1000 + GraceMS, "ws"},
		{Stopped, "", 17_000, ""}, // the restart's own stop
		{Connecting, "ws", 18_000, ""}, {Connecting, "ws", 18_000 + GraceMS, "cf"},
	}
	for _, s := range steps {
		if got := dec(f, s.ph, s.cur, s.now, "", g); got != s.want {
			t.Fatalf("%+v: %q", s, got)
		}
	}
}

func TestSessionBackInTimeStays(t *testing.T) {
	f, g := NewFailover(), grp(ws, httpP, cf)
	for _, s := range []struct {
		ph  Phase
		now int64
	}{{Connecting, 0}, {Connecting, 10_000}, {Connected, 12_000}, {Connecting, 50_000}, {Connecting, 60_000}} {
		if got := dec(f, s.ph, "http", s.now, "", g); got != "" {
			t.Fatalf("%+v: %q", s, got)
		}
	}
}

func TestPinnedOrSingleLeftAlone(t *testing.T) {
	g := grp(ws, httpP, cf)
	if dec(NewFailover(), Failed, "http", 0, "http", g) != "" {
		t.Fatal("pinned")
	}
	if dec(NewFailover(), Failed, "o", 0, "", grp(other)) != "" {
		t.Fatal("single")
	}
	if dec(NewFailover(), Failed, "gone", 0, "", g) != "" {
		t.Fatal("unknown current")
	}
}

func TestUserStopForgets(t *testing.T) {
	f, g := NewFailover(), grp(ws, httpP, cf)
	if dec(f, Failed, "http", 0, "", g) != "ws" {
		t.Fatal("first")
	}
	if dec(f, Stopped, "", RestartWindowMS+1, "", g) != "" {
		t.Fatal("stop")
	}
	if dec(f, Failed, "http", RestartWindowMS+100, "", g) != "ws" {
		t.Fatal("fresh start may use any path")
	}
	if f.Last == "" {
		t.Fatal("reason")
	}
}
