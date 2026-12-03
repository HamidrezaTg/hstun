package paths

import (
	"strings"
	"testing"
	"time"
)

func idList(ps []Path) string {
	var o []string
	for _, p := range ps {
		o = append(o, p.ID)
	}
	return strings.Join(o, ",")
}

func mkGroup(n ...string) Group {
	var g Group
	for _, id := range n {
		g.Paths = append(g.Paths, Path{ID: id, Name: id})
	}
	return g
}

func TestCandidates(t *testing.T) {
	g := mkGroup("a", "b", "c", "d", "e")
	ok := func(ms int) Ping { return Ping{Ms: ms, OK: true} }
	bad := Ping{}
	ping := map[string]Ping{"a": ok(90), "b": ok(20), "c": ok(55), "d": bad, "e": ok(200)}
	cases := []struct {
		name    string
		pin     string
		last    string
		exclude map[string]bool
		ping    map[string]Ping
		max     int
		want    string
	}{
		{"best three by ping", "", "", nil, ping, 0, "b,c,a"},
		{"two", "", "", nil, ping, 2, "b,c"},
		{"pinned is not raced", "d", "", nil, ping, 0, "d"},
		{"unknown pin is ignored", "zzz", "", nil, ping, 0, "b,c,a"},
		{"remembered goes first", "", "e", nil, ping, 0, "e,b,c"},
		{"remembered already first", "", "b", nil, ping, 0, "b,c,a"},
		{"remembered from the middle", "", "a", nil, ping, 0, "a,b,c"},
		{"remembered but ping failed now", "", "d", nil, ping, 0, "b,c,a"},
		{"remembered not in the group", "", "x", nil, ping, 0, "b,c,a"},
		{"excluded are skipped", "", "", map[string]bool{"b": true}, ping, 0, "c,a,e"},
		{"remembered and excluded", "", "b", map[string]bool{"b": true}, ping, 0, "c,a,e"},
		{"all failed: keep the order", "", "", nil, map[string]Ping{"a": bad, "b": bad, "c": bad, "d": bad, "e": bad}, 0, "a,b,c"},
		{"no pings yet: saved order", "", "", nil, nil, 0, "a,b,c"},
		{"no pings yet, remembered first", "", "d", nil, nil, 0, "d,a,b"},
		{"all excluded", "", "", map[string]bool{"a": true, "b": true, "c": true, "d": true, "e": true}, ping, 0, ""},
	}
	for _, c := range cases {
		if got := idList(Candidates(g, c.pin, c.ping, nil, c.last, c.exclude, c.max)); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	if got := idList(Candidates(mkGroup("only"), "", nil, nil, "", nil, 0)); got != "only" {
		t.Fatalf("one path: %q", got)
	}
}

func TestBestMap(t *testing.T) {
	m := BestMap{}
	now := time.Now().UnixMilli()
	if _, ok := m.Get("n1", now); ok {
		t.Fatal("empty")
	}
	m.Remember("n1", "a", 120, now)
	if p, ok := m.Get("n1", now+1000); !ok || p != "a" {
		t.Fatal(p, ok)
	}
	if _, ok := m.Get("n2", now); ok {
		t.Fatal("another network has no memory")
	}
	m.Remember("n1", "b", 80, now+5)
	if p, _ := m.Get("n1", now+10); p != "b" {
		t.Fatal("the last one wins")
	}
	m.Forget("n1", "a") // not the remembered one: stays
	if _, ok := m.Get("n1", now+10); !ok {
		t.Fatal("forgot the wrong path")
	}
	m.Forget("n1", "b")
	if _, ok := m.Get("n1", now+10); ok {
		t.Fatal("not forgotten")
	}
	m.Remember("n1", "a", 1, now)
	if _, ok := m.Get("n1", now+BestTTL.Milliseconds()+1); ok {
		t.Fatal("expired memory used")
	}
	if _, ok := m.Get("n1", now-int64(48*time.Hour/time.Millisecond)); ok {
		t.Fatal("a memory from the future (clock change) used")
	}
	m.Remember("", "a", 1, now) // no network id: nothing
	for i := 0; i < BestKeep+3; i++ {
		m.Remember(string(rune('A'+i)), "p", 1, now+int64(100+i))
	}
	if len(m) != BestKeep {
		t.Fatalf("kept %d networks", len(m))
	}
	if _, ok := m.Get("n1", now+200); ok {
		t.Fatal("the oldest network should have been dropped")
	}
	if _, ok := m.Get(string(rune('A'+BestKeep+2)), now+200); !ok {
		t.Fatal("the newest was dropped")
	}
}
