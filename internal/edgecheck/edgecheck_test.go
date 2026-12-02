package edgecheck

import (
	"bufio"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeOps struct {
	passing map[string]bool
	ranked  []string
	found   []string
	log     []string
}

func (o *fakeOps) Speed(_ context.Context, e string) bool {
	o.log = append(o.log, "speed "+e)
	return o.passing[e]
}
func (o *fakeOps) Rank(_ context.Context, es []string) []string {
	o.log = append(o.log, "rank "+strings.Join(es, ","))
	var out []string
	for _, r := range o.ranked {
		for _, e := range es {
			if r == e {
				out = append(out, r)
			}
		}
	}
	return out
}
func (o *fakeOps) Discover(_ context.Context, k []string) []string {
	o.log = append(o.log, "discover "+strings.Join(k, ","))
	return o.found
}

func set(s ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range s {
		m[x] = true
	}
	return m
}

func TestSequence(t *testing.T) {
	type c struct {
		name          string
		stored, own   []string
		direct        bool
		passing       map[string]bool
		ranked, found []string
		steps, edges  []string
		how           string
		passed        bool
	}
	cases := []c{
		{"best stored passes: done, no scan", []string{"a", "b", "c"}, []string{"o"}, false, set("a"), nil, nil, []string{"speed a"}, []string{"a", "b", "c"}, HowSpeed, true},
		{"best fails, second passes", []string{"a", "b", "c"}, nil, false, set("b"), nil, nil, []string{"speed a", "speed b"}, []string{"b", "a", "c"}, HowSpeed, true},
		{"one stored edge, it passes", []string{"a"}, nil, false, set("a"), nil, nil, []string{"speed a"}, []string{"a"}, HowSpeed, true},
		{"both fail, best of the rest passes", []string{"a", "b", "c", "d"}, nil, false, set("d"), []string{"d", "c"}, nil, []string{"speed a", "speed b", "rank c,d", "speed d"}, []string{"d", "c"}, HowSpeed, true},
		{"ranked best fails: discovery", []string{"a", "b", "c"}, []string{"o"}, false, set("x", "z"), []string{"c"}, []string{"x", "y", "z"},
			[]string{"speed a", "speed b", "rank c", "speed c", "discover o,a,b,c", "speed x", "speed y", "speed z"}, []string{"x", "z"}, HowScan, true},
		{"nothing stored: straight to discovery", nil, []string{"o"}, false, set("n1"), nil, []string{"n1", "n2"}, []string{"discover o", "speed n1", "speed n2"}, []string{"n1"}, HowScan, true},
		{"discovery tests at most five", nil, nil, false, set("e6"), nil, []string{"e1", "e2", "e3", "e4", "e5", "e6", "e7"},
			[]string{"discover ", "speed e1", "speed e2", "speed e3", "speed e4", "speed e5"}, nil, "", false},
		{"nothing passes: failure, old list kept", []string{"a", "b", "c"}, nil, false, set(), []string{"c"}, []string{"x"},
			[]string{"speed a", "speed b", "rank c", "speed c", "discover a,b,c", "speed x"}, []string{"a", "b", "c"}, "", false},
		{"scan now skips step 2", []string{"a", "b"}, nil, true, set("b"), []string{"b", "a"}, nil, []string{"rank a,b", "speed b"}, []string{"b", "a"}, HowSpeed, true},
		{"scan now, ranked best fails: discovery", []string{"a"}, nil, true, set("n"), []string{"a"}, []string{"n"}, []string{"rank a", "speed a", "discover a", "speed n"}, []string{"n"}, HowScan, true},
		{"no handshake answers among the rest", []string{"a", "b", "c"}, nil, false, set("n"), nil, []string{"n"}, []string{"speed a", "speed b", "rank c", "discover a,b,c", "speed n"}, []string{"n"}, HowScan, true},
	}
	for _, c := range cases {
		o := &fakeOps{passing: c.passing, ranked: c.ranked, found: c.found}
		out := Verify(context.Background(), o, c.stored, c.own, c.direct)
		if !reflect.DeepEqual(o.log, c.steps) {
			t.Errorf("%s: steps %q want %q", c.name, o.log, c.steps)
		}
		if out.Passed != c.passed || out.How != c.how || !(len(out.Edges) == 0 && len(c.edges) == 0 || reflect.DeepEqual(out.Edges, c.edges)) {
			t.Errorf("%s: %+v", c.name, out)
		}
	}
}

func TestSpeedPasses(t *testing.T) {
	for _, c := range []struct {
		d, u float64
		e    string
		want bool
	}{{5, 2, "", true}, {1, 0.25, "", true}, {0.9, 5, "", false}, {5, 0.2, "", false}, {9, 9, "timeout", false}, {0, 0, "", false}} {
		if SpeedPasses(c.d, c.u, c.e) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestLiveVerified(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		b, s int64
		want bool
	}{{5 * mb, 20, true}, {5*mb - 1, 5, false}, {5 * mb, 60, false}, {50 * mb, 100, true}, {5 * mb, 0, false}, {0, 0, false}} {
		if LiveVerified(c.b, c.s) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestSchedule(t *testing.T) {
	const h = int64(3_600_000)
	now := time.UnixMilli(1000 * h)
	rec := func(v, c int64) *Scan { return &Scan{Edges: []string{"a"}, Verified: v, Checked: c} }
	n := now.UnixMilli()
	for _, c := range []struct {
		hours int
		r     *Scan
		want  bool
	}{
		{24, nil, true}, {0, nil, false}, {24, rec(n-23*h, 0), false}, {24, rec(n-25*h, 0), true}, {48, rec(n-25*h, 0), false},
		{48, rec(n-49*h, 0), true}, {24, rec(n-100*h, n-2*h), false}, {24, rec(0, n-30*h), true}, {24, rec(n+5*h, 0), true}, {24, &Scan{}, true},
	} {
		if got := Due(time.Duration(c.hours)*time.Hour, c.r, now); got != c.want {
			t.Errorf("%d h %+v: %v", c.hours, c.r, got)
		}
	}
	a, b := now.Add(-59*time.Minute), now.Add(-61*time.Minute)
	f := now.Add(time.Millisecond)
	if !FailureAllowed(nil, now) || FailureAllowed(&a, now) || !FailureAllowed(&b, now) || !FailureAllowed(&f, now) {
		t.Fatal("failure gap")
	}
}

func TestFailureWatch(t *testing.T) {
	var w FailureWatch
	t0 := time.Unix(0, 0)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	steps := []struct {
		failed, conn bool
		id           string
		d            time.Duration
		want         string
	}{
		{false, true, "p", 0, ""}, {false, true, "p", FailingAfter - 1, ""}, {false, true, "p", FailingAfter, "p"},
		{false, false, "p", 25 * time.Second, ""}, {false, true, "p", 26 * time.Second, ""},
		{true, false, "q", 27 * time.Second, "q"}, {false, true, "r", 28 * time.Second, ""}, {false, true, "", 99 * time.Second, ""},
	}
	for i, s := range steps {
		if got := w.Update(s.failed, s.conn, s.id, at(s.d)); got != s.want {
			t.Errorf("step %d: %q", i, got)
		}
	}
}

func TestRecordsPerNetwork(t *testing.T) {
	r := Records{}
	r.Put("wifi", []string{"p1", "p2"}, Scan{Edges: []string{"1.1.1.1:443", "2.2.2.2:443"}, Verified: 5, How: HowSpeed, Checked: 5})
	r.Put("cell", []string{"p1"}, Scan{Edges: []string{"3.3.3.3:443"}, Verified: 9, How: HowScan, Checked: 9})
	if !reflect.DeepEqual(r.Stored("wifi", "p2"), []string{"1.1.1.1:443", "2.2.2.2:443"}) || !reflect.DeepEqual(r.Stored("cell", "p1"), []string{"3.3.3.3:443"}) ||
		r.Stored("cell", "p2") != nil || r.Stored("other", "p1") != nil {
		t.Fatal("per network")
	}
	r.Prune(map[string]bool{"p1": true})
	if r.Stored("wifi", "p2") != nil || r.Stored("cell", "p1") == nil {
		t.Fatal("prune")
	}
	r = Records{}
	for i := int64(1); i <= MaxNetworks+3; i++ {
		r.Put("net"+string(rune('a'+i)), []string{"p"}, Scan{Edges: []string{"e"}, Verified: i, Checked: i})
	}
	if len(r) != MaxNetworks {
		t.Fatal(len(r))
	}
	if _, ok := r["net"+string(rune('a'+MaxNetworks+3))]; !ok {
		t.Fatal("newest kept")
	}
	if _, ok := r["netb"]; ok {
		t.Fatal("oldest forgotten")
	}
}

func TestLearnFromTraffic(t *testing.T) {
	const mb = 1 << 20
	now := time.UnixMilli(10_000 * 3_600_000)
	use := func(a string, b, act int64) EdgeUse {
		return EdgeUse{Addr: a, Bytes: b, ActiveS: act, LastAt: now.Unix() - 5}
	}
	rec := &Scan{Edges: []string{"a:443", "b:443"}, Checked: 1}
	if _, ok := LearnFromTraffic(rec, []EdgeUse{use("a:443", mb, 5), use("b:443", 8*mb, 10)}, 0, now); ok {
		t.Fatal("only the best stored edge counts")
	}
	out, ok := LearnFromTraffic(rec, []EdgeUse{use("a:443", 8*mb, 10), use("b:443", 0, 0)}, 0, now)
	if !ok || out.Verified != now.UnixMilli() || out.How != HowLive || !reflect.DeepEqual(out.Edges, []string{"a:443", "b:443"}) {
		t.Fatalf("%+v", out)
	}
	if _, ok := LearnFromTraffic(rec, []EdgeUse{use("a:443", 8*mb, 10)}, now.UnixMilli()-1000, now); ok {
		t.Fatal("once an hour")
	}
	out, ok = LearnFromTraffic(nil, []EdgeUse{use("x:443", 0, 0), use("y:443", 9*mb, 9)}, 0, now)
	if !ok || !reflect.DeepEqual(out.Edges, []string{"y:443", "x:443"}) {
		t.Fatalf("%+v", out)
	}
	old := EdgeUse{Addr: "z:443", Bytes: 9 * mb, ActiveS: 9, LastAt: now.Unix() - 3600}
	if _, ok := LearnFromTraffic(nil, []EdgeUse{old}, 0, now); ok {
		t.Fatal("old traffic")
	}
}

func TestRoutesAndKey(t *testing.T) {
	tbl := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"eth0\t00000000\t0100A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"eth0\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n"
	i, g := parseRoutes(bufio.NewScanner(strings.NewReader(tbl)))
	if i != "eth0" || g != "192.168.0.1" {
		t.Fatal(i, g)
	}
	if netKey("", "") != "default" || netKey("eth0", "1.1.1.1") == netKey("eth0", "1.1.1.2") || !strings.HasPrefix(netKey("a", "b"), "gw:") {
		t.Fatal("key")
	}
}
