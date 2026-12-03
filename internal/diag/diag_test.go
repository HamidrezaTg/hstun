package diag

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hstun/internal/paths"
)

var allowed = map[string]bool{"hel.example.org": true, "104.16.1.1": true}

func TestScrubbingTable(t *testing.T) {
	const drop = "\x00"
	long := strings.Repeat("ab", 32)
	table := [][2]string{
		// a destination with a port that is not ours: the whole line goes
		{"12:00:01 WARN dial tcp 93.184.216.34:443: i/o timeout", drop},
		{"12:00:01 WARN stream to www.example.com:443 failed", drop},
		{"12:00:01 WARN stream to [2001:db8::1]:443 failed", drop},
		{"12:00:01 ERROR GET https://api.example.com/v1/x returned 500", drop},
		{"12:00:01 WARN proxy via socks5://user:pw@10.0.0.1:1080 refused", drop},
		// our server and edge keep their names; the port too
		{"12:00:02 WARN session to hel.example.org:443 ended: EOF", "12:00:02 WARN session to hel.example.org:443 ended: EOF"},
		{"12:00:02 WARN edge 104.16.1.1:443 handshake failed", "12:00:02 WARN edge 104.16.1.1:443 handshake failed"},
		// addresses and names without a port become x
		{"12:00:03 WARN resolver 8.8.8.8 did not answer", "12:00:03 WARN resolver x did not answer"},
		{"12:00:03 WARN lookup of cdn.example.net failed", "12:00:03 WARN lookup of x failed"},
		{"12:00:03 WARN lookup of Mixed.Case.Example.COM failed", "12:00:03 WARN lookup of x failed"},
		{"12:00:03 WARN peer 2001:db8:85a3::8a2e:370:7334 reset", "12:00:03 WARN peer x reset"},
		{"12:00:03 WARN peer ::1 reset", "12:00:03 WARN peer x reset"},
		{"12:00:03 WARN peer fe80::1 and 1.2.3.4 gone", "12:00:03 WARN peer x and x gone"},
		{"12:00:03 WARN user mail me@example.com about it", "12:00:03 WARN user mail x about it"},
		// secrets: pair codes, long tokens, secret paths
		{"12:00:04 ERROR bad code hstun-pair:c2VydmVyPXguZXhhbXBsZTo0NDMK", "12:00:04 ERROR bad code x"},
		{"12:00:04 ERROR key " + long + " rejected", "12:00:04 ERROR key x rejected"},
		{"12:00:04 WARN path /hstun-ws-9f3a2c1b not found", "12:00:04 WARN path /x not found"},
		// harmless text stays: times, versions, counters
		{"12:00:05 WARN 3 of 8 streams failed after 12:34:56 (v0.10.0)", "12:00:05 WARN 3 of 8 streams failed after 12:34:56 (v0.10.0)"},
		{"WARN no time prefix 5 sessions", "WARN no time prefix 5 sessions"},
		// look-around edge cases of the Go port
		{"WARN version 1.2.3.4567 built", "WARN version 1.2.3.4567 built"},
		{"WARN a1.2.3.4 b", "WARN a1.2.3.4 b"},
		{"WARN foo.bar.baz1 x", "WARN x.baz1 x"},
	}
	for _, c := range table {
		got, ok := ScrubLog(c[0], allowed)
		if c[1] == drop {
			if ok {
				t.Errorf("%q: kept as %q", c[0], got)
			}
			continue
		}
		if !ok || got != c[1] {
			t.Errorf("%q:\n got %q (%v)\nwant %q", c[0], got, ok, c[1])
		}
	}
	// case does not hide our own name
	if got, ok := ScrubLog("WARN HEL.example.org down", allowed); !ok || got != "WARN HEL.example.org down" {
		t.Errorf("%q", got)
	}
}

func TestStacksKeepShape(t *testing.T) {
	stack := "java.net.UnknownHostException: Unable to resolve host \"api.secret-site.com\": No address\n" +
		"\tat java.net.Inet6AddressImpl.lookupAllHostAddr(Native Method)\n" +
		"\tat org.ptunnel.android.vpn.PTunnelVpnService.connect(PTunnelVpnService.kt:118)\n" +
		"\tat kotlinx.coroutines.DispatchedTask.run(DispatchedTask.kt:100)\n" +
		"Caused by: java.io.IOException: failed to reach 10.1.2.3:8443 via https://x.example.net/p"
	out := ScrubStack(stack, allowed)
	for _, bad := range []string{"secret-site", "10.1.2.3", "example.net"} {
		if strings.Contains(out, bad) {
			t.Fatalf("%s in %s", bad, out)
		}
	}
	for _, keep := range []string{"org.ptunnel.android.vpn.PTunnelVpnService.connect(PTunnelVpnService.kt:118)", "kotlinx.coroutines.DispatchedTask.run"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("lost %s in %s", keep, out)
		}
	}
	if n := len(strings.Split(out, "\n")); n != 5 {
		t.Fatalf("%d lines", n)
	}
	if len(ScrubStack(strings.Repeat("x", 20_000), allowed)) > MaxStack {
		t.Fatal("stack cap")
	}
}

func TestOnlyWarningsAndErrors(t *testing.T) {
	log := []string{"12:00:00 INFO tunnel started", "12:00:01 WARN a", "12:00:02 ERROR b", "12:00:03 start failed: boom", "12:00:04 DEBUG c", "WARN no time"}
	got := ErrorLines(log)
	want := []string{"12:00:01 WARN a", "12:00:02 ERROR b", "12:00:03 start failed: boom", "WARN no time"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatal(got)
	}
	var many []string
	for i := range 500 {
		many = append(many, "12:00:00 WARN line "+itoa(i))
	}
	e := ErrorLines(many)
	if len(e) != MaxLogs || e[len(e)-1] != "12:00:00 WARN line 499" {
		t.Fatal(len(e), e[len(e)-1])
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestSHAKeyAndEndpoint(t *testing.T) {
	k := PathKey("HEL.example.org:443", "ws")
	if len(k) != 16 || k != PathKey("hel.example.org:443", "ws") || k == PathKey("hel.example.org:443", "http") {
		t.Fatal(k)
	}
	for in, want := range map[string]string{
		"https://s.example/sub/abc?x=1#f": "https://s.example/sub/abc/report",
		"https://s.example/sub/abc/":      "https://s.example/sub/abc/report",
	} {
		if got := Endpoint(in, "/report"); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func ledgerWithData() (*Ledger, []PathInfo) {
	k1, k2 := PathKey("hel.example.org:443", "ws"), PathKey("cf.example.org:443", "chunk")
	l := NewLedger()
	l.Since = 1
	l.Paths[k1] = PathCounters{Connects: 5, Fails: 2, Drops: 1, ConnectedS: 3600, BytesDown: 1000, BytesUp: 500, Errors: map[string]int{"timeout": 2}}
	l.Nets["gw:aa"] = NetRecord{Info: NetInfo{Kind: "other", IPv6: true}, ASN: 44244, Org: "Example ISP", CC: "IR", AsnTry: 5, Paths: []string{k1, k2}}
	l.Nets["gw:bb"] = NetRecord{Info: NetInfo{Kind: "cell"}, Paths: []string{"other-sub-key"}}
	ping := 42
	return l, []PathInfo{
		{Key: k1, Name: "Helsinki · ws direct", Carrier: "ws", Host: "hel.example.org", Ping: &ping, HasSpeed: true, Down: 12.5, Up: 3.25},
		{Key: k2, Name: "Helsinki · chunk CF", Carrier: "chunk", Host: "cf.example.org", Edges: []string{"104.16.1.1:443", "104.16.2.2:443"}, Verified: 1_999_500_000_000, How: "live"},
	}
}

func input(l *Ledger, ps []PathInfo, log []string, cr []Crash) Input {
	return Input{App: "0.10.0", OS: "linux 6.1", NetKind: "other", Ledger: l, Paths: ps, Log: log, Crashes: cr, Now: time.Unix(2_000_000_000, 0), Since: time.Unix(1_999_000_000, 0)}
}

func TestReportSchemaV1(t *testing.T) {
	l, ps := ledgerWithData()
	out := Build(input(l, ps, []string{"12:00:00 WARN something failed"}, []Crash{{At: 1_999_900_000, Type: "java.lang.IllegalStateException", Stack: "boom\n\tat org.ptunnel.Foo.bar(Foo.kt:1)"}}))
	var o struct {
		V     int    `json:"v"`
		App   string `json:"app"`
		OS    string `json:"os"`
		Net   string `json:"net"`
		Since int64  `json:"since"`
		Until int64  `json:"until"`
		Paths []struct {
			Key, Carrier string
			Connects     int
			Fails        int
			Drops        int
			Errors       map[string]int
			PingMs       int     `json:"ping_ms"`
			DownMbit     float64 `json:"down_mbit"`
			UpMbit       float64 `json:"up_mbit"`
			BytesDown    int64   `json:"bytes_down"`
			ConnectedS   int64   `json:"connected_s"`
			Edge         string
			Edges        []struct {
				IP, Verified string
				At           int64
			}
		}
		Networks []struct {
			Net   string
			ASN   int64
			Org   string
			CC    string
			IPv6  bool `json:"ipv6"`
			Paths []string
		}
		Crashes []any
		Logs    []string
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatal(err)
	}
	if o.V != 1 || o.App != "0.10.0" || o.OS != "linux 6.1" || o.Net != "other" || o.Since != 1_999_000_000 || o.Until != 2_000_000_000 || len(o.Paths) != 2 {
		t.Fatalf("%+v", o)
	}
	p1 := o.Paths[0]
	if len(p1.Key) != 16 || p1.Carrier != "ws" || p1.Connects != 5 || p1.Fails != 2 || p1.Drops != 1 || p1.Errors["timeout"] != 2 || p1.PingMs != 42 || p1.DownMbit != 12.5 || p1.UpMbit != 3.25 || p1.BytesDown != 1000 || p1.ConnectedS != 3600 {
		t.Fatalf("%+v", p1)
	}
	p2 := o.Paths[1]
	if p2.Edge != "104.16.1.1" || p2.Edges[0].Verified != "traffic" || p2.Edges[0].At != 1_999_500_000 || p2.Edges[1].Verified != "none" {
		t.Fatalf("%+v", p2)
	}
	if len(o.Networks) != 1 || o.Networks[0].Net != "other" || o.Networks[0].ASN != 44244 || o.Networks[0].Org != "Example ISP" || o.Networks[0].CC != "IR" || !o.Networks[0].IPv6 || len(o.Networks[0].Paths) != 2 {
		t.Fatalf("%+v", o.Networks)
	}
	if len(o.Crashes) != 1 || len(o.Logs) != 1 || strings.Contains(out, "gw:aa") {
		t.Fatal(out)
	}
}

func TestReportNeverHasWhatItMustNot(t *testing.T) {
	l, ps := ledgerWithData()
	log := []string{
		"12:00:00 WARN dial tcp 93.184.216.34:443: refused", "12:00:01 ERROR resolve api.private-bank.example failed",
		"12:00:02 WARN code hstun-pair:AAAABBBBCCCCDDDDEEEEFFFF", "12:00:03 WARN my address is 203.0.113.99",
	}
	out := Build(input(l, ps, log, []Crash{{At: 1, Type: "java.io.IOException", Stack: "x: failed to reach 203.0.113.77:443 for www.bank.example"}}))
	for _, bad := range []string{"93.184.216.34", "private-bank", "AAAABBBB", "203.0.113.99", "203.0.113.77", "bank.example", "hstun-pair", "hel.example.org:443", "cf.example.org"} {
		if strings.Contains(out, bad) {
			t.Errorf("the report holds %s: %s", bad, out)
		}
	}
}

func TestReportStaysUnder64KiB(t *testing.T) {
	stack := "java.lang.Error\n" + strings.Repeat("\tat org.ptunnel.Foo.bar(Foo.kt:1)\n", 2000)
	var logs []string
	for i := range 200 {
		logs = append(logs, "12:00:00 WARN "+strings.Repeat("word ", 200)+itoa(i))
	}
	var crashes []Crash
	for i := range 8 {
		crashes = append(crashes, Crash{At: int64(i), Type: "java.lang.Error", Stack: stack})
	}
	var many []PathInfo
	for i := range 900 {
		many = append(many, PathInfo{Key: PathKey("h"+itoa(i)+".example.org:443", "ws"), Name: strings.Repeat("Path number "+itoa(i)+" with a long name ", 2), Carrier: "ws", Host: "h" + itoa(i) + ".example.org"})
	}
	out := Build(input(NewLedger(), many, logs, crashes))
	if len(out) > MaxReport || !json.Valid([]byte(out)) {
		t.Fatal(len(out))
	}
	l, ps := ledgerWithData()
	var fifty []string
	for i := range 50 {
		fifty = append(fifty, "12:00:00 WARN line "+itoa(i))
	}
	var o struct{ Logs []string }
	_ = json.Unmarshal([]byte(Build(input(l, ps, fifty, nil))), &o)
	if len(o.Logs) != 50 {
		t.Fatal(len(o.Logs))
	}
}

func TestSchedule(t *testing.T) {
	now := time.Unix(1000*3600, 0)
	h := time.Hour
	for _, c := range []struct {
		last  time.Time
		crash bool
		want  bool
	}{
		{time.Time{}, false, true}, {now.Add(-23 * h), false, false}, {now.Add(-25 * h), false, true}, {now.Add(-2 * h), true, true},
		{now.Add(-30 * time.Minute), true, false}, {now.Add(-2 * h), false, false}, {now.Add(h), false, true},
	} {
		if ReportDue(c.last, now, c.crash) != c.want {
			t.Errorf("%+v", c)
		}
	}
	n := now.UnixMilli()
	if !ASNDue(nil, n) || !ASNDue(&NetRecord{}, n) || ASNDue(&NetRecord{AsnTry: n - 23*h.Milliseconds()}, n) || !ASNDue(&NetRecord{AsnTry: n - 25*h.Milliseconds()}, n) {
		t.Fatal("asn due")
	}
}

func TestClassifyError(t *testing.T) {
	for in, want := range map[string]string{
		"": "other", "dial tcp: lookup x: no such host": "dns", "i/o timeout": "timeout", "connection refused": "refused", "network is unreachable": "unreachable",
		"x509: certificate": "tls", "hello rejected": "auth", "connection reset by peer": "reset", "weird": "other",
	} {
		if ClassifyError(in) != want {
			t.Errorf("%q: %s", in, ClassifyError(in))
		}
	}
}

func TestTracker(t *testing.T) {
	l := NewLedger()
	tr := NewTracker()
	k := "key1"
	st := func(ph paths.Phase, down int64) Status {
		return Status{Phase: ph, PathID: "p", Key: k, BytesDown: down, Net: "gw:1", Info: NetInfo{Kind: "other"}}
	}
	s := time.Second
	tr.OnStatus(l, st(paths.Starting, 0), 0, 1000)
	tr.OnStatus(l, st(paths.Connected, 0), 2*s, 1000)
	tr.OnStatus(l, st(paths.Connected, 5000), 12*s, 1000)
	tr.OnStatus(l, st(paths.Connecting, 5000), 13*s, 1000) // a drop
	tr.OnStatus(l, st(paths.Connecting, 5000), 40*s, 1000) // 27 s without: a failed attempt
	c := l.Paths[k]
	if c.Connects != 1 || c.Drops != 1 || c.ConnectedS != 11 || c.BytesDown != 5000 || c.Fails != 1 || c.Errors["timeout"] != 1 {
		t.Fatalf("%+v", c)
	}
	if l.Since != 1000 || len(l.Nets["gw:1"].Paths) != 1 {
		t.Fatalf("%+v", l)
	}
	tr.OnStatus(l, Status{Phase: paths.Failed, PathID: "q", Key: "key2", Err: "dial: connection refused"}, 50*s, 1000)
	if l.Paths["key2"].Errors["refused"] != 1 {
		t.Fatalf("%+v", l.Paths["key2"])
	}
	// a path of a subscription without reports is not counted
	tr.OnStatus(l, Status{Phase: paths.Connected, PathID: "z"}, 60*s, 1000)
	if len(l.Paths) != 2 {
		t.Fatal(len(l.Paths))
	}
	l.Reported([]string{k}, 5000)
	if _, ok := l.Paths[k]; ok || l.Since != 5000 {
		t.Fatal("reported")
	}
}
