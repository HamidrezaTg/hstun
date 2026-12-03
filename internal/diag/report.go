package diag

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Report limits and schedule.
const (
	Schema     = 1
	MaxReport  = 64 * 1024
	MaxLogs    = 200
	MaxCrashes = 5
	Day        = 24 * time.Hour
	// CrashGap: after a crash a report may go out sooner, but not more than once an hour.
	CrashGap = time.Hour
	// FailingAfter is how long without a session counts as a failed attempt (the same bar as the edge check's).
	FailingAfter = 20 * time.Second
)

// NetInfo is what the OS says about a network (the agent: kind "other").
type NetInfo struct {
	Kind       string `json:"k"`
	MccMnc     string `json:"mm,omitempty"`
	Operator   string `json:"op,omitempty"`
	IPv6       bool   `json:"v6,omitempty"`
	PrivateDNS bool   `json:"pd,omitempty"`
}

// PathCounters is what was counted for one path since the last report.
type PathCounters struct {
	Connects   int            `json:"c,omitempty"`
	Fails      int            `json:"f,omitempty"`
	Drops      int            `json:"d,omitempty"`
	ConnectedS int64          `json:"s,omitempty"`
	BytesDown  int64          `json:"bd,omitempty"`
	BytesUp    int64          `json:"bu,omitempty"`
	Errors     map[string]int `json:"e,omitempty"`
}

// NetRecord is what is known about one network (keyed by the edge check's network id, which is never reported).
type NetRecord struct {
	Info   NetInfo  `json:"info"`
	ASN    int64    `json:"asn,omitempty"`
	Org    string   `json:"org,omitempty"`
	CC     string   `json:"cc,omitempty"`
	AsnTry int64    `json:"try,omitempty"` // unix ms of the last ASN question, answered or not
	Paths  []string `json:"paths,omitempty"`
}

// Ledger is the counters kept between reports.
type Ledger struct {
	Since int64                   `json:"since"` // unix ms
	Paths map[string]PathCounters `json:"paths"`
	Nets  map[string]NetRecord    `json:"nets"`
}

const (
	maxLedgerPaths = 200
	maxLedgerNets  = 8
)

// NewLedger returns an empty ledger.
func NewLedger() *Ledger {
	return &Ledger{Paths: map[string]PathCounters{}, Nets: map[string]NetRecord{}}
}

func (l *Ledger) fix() {
	if l.Paths == nil {
		l.Paths = map[string]PathCounters{}
	}
	if l.Nets == nil {
		l.Nets = map[string]NetRecord{}
	}
}

// WithPath changes the counters of key by f; the first change also starts the period.
func (l *Ledger) WithPath(key string, nowMs int64, f func(*PathCounters)) {
	l.fix()
	c, ok := l.Paths[key]
	if !ok && len(l.Paths) >= maxLedgerPaths {
		return
	}
	c.Errors = maps(c.Errors)
	f(&c)
	l.Paths[key] = c
	if l.Since == 0 {
		l.Since = nowMs
	}
}

func maps(m map[string]int) map[string]int {
	o := make(map[string]int, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

// WithNet remembers that key was used on network net (info is what the OS says; the ISP, when known, stays).
func (l *Ledger) WithNet(net string, info NetInfo, key string) {
	l.fix()
	r := l.Nets[net]
	r.Info = info
	if key != "" && !slices.Contains(r.Paths, key) {
		r.Paths = append(r.Paths, key)
	}
	l.Nets[net] = r
	for len(l.Nets) > maxLedgerNets {
		drop, at := "", int64(-1)
		for n, v := range l.Nets {
			if n != net && (at < 0 || v.AsnTry < at) {
				drop, at = n, v.AsnTry
			}
		}
		if drop == "" {
			break
		}
		delete(l.Nets, drop)
	}
}

// WithASN records the answer of /asn (asn <= 0: only that it was asked).
func (l *Ledger) WithASN(net string, asn int64, org, cc string, tryMs int64) {
	l.fix()
	r := l.Nets[net]
	if r.Info.Kind == "" {
		r.Info.Kind = "other"
	}
	if asn > 0 {
		r.ASN, r.Org, r.CC = asn, org, cc
	}
	r.AsnTry = tryMs
	l.Nets[net] = r
}

// Reported starts the counters of keys again (they were reported).
func (l *Ledger) Reported(keys []string, nowMs int64) {
	l.fix()
	l.Since = nowMs
	for _, k := range keys {
		delete(l.Paths, k)
	}
}

// PathKey is the opaque id of a path in reports: the same everywhere, so the provider can match it, and it cannot be turned back into
// a name. "ptunnel-path\x00" + server (lower case) + "|" + carrier, SHA-256, 16 hex characters.
func PathKey(server, carrier string) string {
	h := sha256.Sum256([]byte("ptunnel-path\x00" + strings.ToLower(server) + "|" + carrier))
	return hex.EncodeToString(h[:])[:16]
}

// ClassifyError is the kind of an error message, for the counts: dns, timeout, refused, reset, tls, auth, unreachable, permission
// or other. Never the message itself.
func ClassifyError(msg string) string {
	m := strings.ToLower(msg)
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(m, x) {
				return true
			}
		}
		return false
	}
	switch {
	case m == "":
		return "other"
	case has("no such host", "lookup", "dns", "resolve"):
		return "dns"
	case has("timeout", "timed out", "deadline"):
		return "timeout"
	case has("refused"):
		return "refused"
	case has("unreachable", "no route"):
		return "unreachable"
	case has("certificate", "x509", "tls"):
		return "tls"
	case has("auth", "denied", "forbidden", "unauthorized", "hello"):
		return "auth"
	case has("reset", "broken pipe", "eof", "closed"):
		return "reset"
	case has("permission", "revoked"):
		return "permission"
	}
	return "other"
}

// ---- the report ----

// Crash is a saved crash (the agent has none; the field stays for the schema).
type Crash struct {
	At    int64  `json:"at"`
	Type  string `json:"type"`
	Stack string `json:"stack"`
}

// PathInfo is one path of the subscription the report goes to.
type PathInfo struct {
	Key, Name, Carrier, Host string
	// Own and Known are the path's own edges and every edge stored for it on any network (their hosts may stay in log lines).
	Own, Known []string
	// Edges are the stored edges on the current network (best first); Verified (unix ms, 0 = not) and How say how the first was verified.
	Edges    []string
	Verified int64
	How      string
	Ping     *int
	HasSpeed bool
	Down, Up float64
}

// Input is what goes into one report.
type Input struct {
	App, OS, NetKind string
	Ledger           *Ledger
	Paths            []PathInfo
	Log              []string
	Crashes          []Crash
	Now, Since       time.Time
}

// AllowedNames are the names that may stay in the report's text: the servers' host names and the edge addresses of the paths.
func AllowedNames(ps []PathInfo) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		out[strings.ToLower(p.Host)] = true
		for _, e := range slices.Concat(p.Own, p.Known, p.Edges) {
			out[strings.ToLower(edgeIP(e))] = true
		}
	}
	return out
}

func edgeIP(e string) string {
	if i := strings.LastIndex(e, ":"); i >= 0 {
		e = e[:i]
	}
	return strings.Trim(e, "[]")
}

var levelRe = regexp.MustCompile(`^(?:\d{2}:\d{2}:\d{2} )?(?:WARN|ERROR)\b`)

// ErrorLines are the recent warning and error lines (and the ones that say "failed"), newest last, at most MaxLogs.
func ErrorLines(log []string) []string {
	var out []string
	for _, l := range log {
		if levelRe.MatchString(l) || strings.Contains(l, "failed") {
			out = append(out, l)
		}
	}
	if len(out) > MaxLogs {
		out = out[len(out)-MaxLogs:]
	}
	return out
}

var classRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.$]*$`)

type jEdge struct {
	IP       string `json:"ip"`
	Verified string `json:"verified"`
	At       int64  `json:"at"`
}
type jPath struct {
	Key        string         `json:"key"`
	Name       string         `json:"name"`
	Carrier    string         `json:"carrier"`
	Connects   int            `json:"connects"`
	Fails      int            `json:"fails"`
	Errors     map[string]int `json:"errors"`
	PingMs     *int           `json:"ping_ms,omitempty"`
	DownMbit   *float64       `json:"down_mbit,omitempty"`
	UpMbit     *float64       `json:"up_mbit,omitempty"`
	BytesDown  int64          `json:"bytes_down"`
	BytesUp    int64          `json:"bytes_up"`
	Drops      int            `json:"drops"`
	ConnectedS int64          `json:"connected_s"`
	Edge       string         `json:"edge"`
	Edges      []jEdge        `json:"edges"`
}
type jNet struct {
	Net        string   `json:"net"`
	ASN        int64    `json:"asn"`
	Org        string   `json:"org"`
	CC         string   `json:"cc"`
	MccMnc     string   `json:"mcc_mnc"`
	Operator   string   `json:"operator"`
	IPv6       bool     `json:"ipv6"`
	PrivateDNS bool     `json:"private_dns"`
	Paths      []string `json:"paths"`
}
type jReport struct {
	V       int      `json:"v"`
	App     string   `json:"app"`
	OS      string   `json:"os"`
	Net     string   `json:"net"`
	Since   int64    `json:"since"`
	Until   int64    `json:"until"`
	Paths   []jPath  `json:"paths"`
	Nets    []jNet   `json:"networks"`
	Crashes []Crash  `json:"crashes"`
	Logs    []string `json:"logs"`
}

// Build is the report as JSON (schema v1), at most MaxReport bytes: the logs shrink first, then the stacks, then the paths.
func Build(in Input) string {
	led := in.Ledger
	if led == nil {
		led = NewLedger()
	}
	allowed := AllowedNames(in.Paths)
	seen := map[string]bool{}
	var infos []PathInfo
	for _, p := range in.Paths {
		if !seen[p.Key] {
			seen[p.Key] = true
			infos = append(infos, p)
		}
	}
	logs := []string{}
	for _, l := range ErrorLines(in.Log) {
		if s, ok := ScrubLog(l, allowed); ok {
			logs = append(logs, s)
		}
	}
	crashes := []Crash{}
	cs := in.Crashes
	if len(cs) > MaxCrashes {
		cs = cs[len(cs)-MaxCrashes:]
	}
	for _, c := range cs {
		t := c.Type
		if len(t) > 120 {
			t = t[:120]
		}
		if !classRe.MatchString(t) {
			t = "x"
		}
		crashes = append(crashes, Crash{At: c.At, Type: t, Stack: ScrubStack(c.Stack, allowed)})
	}
	var paths []jPath
	for _, p := range infos {
		c := led.Paths[p.Key]
		errs := c.Errors
		if errs == nil {
			errs = map[string]int{}
		}
		edges := p.Edges
		if len(edges) > 5 {
			edges = edges[:5]
		}
		jp := jPath{
			Key: p.Key, Name: trunc(p.Name, 80), Carrier: p.Carrier, Connects: c.Connects, Fails: c.Fails, Errors: errs, PingMs: p.Ping,
			BytesDown: c.BytesDown, BytesUp: c.BytesUp, Drops: c.Drops, ConnectedS: c.ConnectedS, Edges: []jEdge{},
		}
		if p.HasSpeed {
			d, u := p.Down, p.Up
			jp.DownMbit, jp.UpMbit = &d, &u
		}
		if len(edges) > 0 {
			jp.Edge = edgeIP(edges[0])
		}
		for i, e := range edges {
			how := "none"
			if i == 0 && p.Verified > 0 {
				switch p.How {
				case "live":
					how = "traffic"
				case "speed":
					how = "speed"
				case "scan":
					how = "scan"
				}
			}
			at := int64(0)
			if how != "none" {
				at = p.Verified / 1000
			}
			jp.Edges = append(jp.Edges, jEdge{IP: edgeIP(e), Verified: how, At: at})
		}
		paths = append(paths, jp)
	}
	var nets []jNet
	netIDs := make([]string, 0, len(led.Nets))
	for id := range led.Nets {
		netIDs = append(netIDs, id)
	}
	sort.Strings(netIDs)
	for _, id := range netIDs {
		n := led.Nets[id]
		var ps []string
		for _, k := range n.Paths {
			if seen[k] {
				ps = append(ps, k)
			}
		}
		if len(ps) == 0 {
			continue
		}
		sort.Strings(ps)
		kind := n.Info.Kind
		if kind == "" {
			kind = "other"
		}
		nets = append(nets, jNet{Net: kind, ASN: n.ASN, Org: n.Org, CC: n.CC, MccMnc: n.Info.MccMnc, Operator: n.Info.Operator, IPv6: n.Info.IPv6, PrivateDNS: n.Info.PrivateDNS, Paths: ps})
	}
	if paths == nil {
		paths = []jPath{}
	}
	if nets == nil {
		nets = []jNet{}
	}
	kind := in.NetKind
	if kind == "" {
		kind = "other"
	}
	render := func() string {
		b, _ := json.Marshal(jReport{V: Schema, App: in.App, OS: in.OS, Net: kind, Since: in.Since.Unix(), Until: in.Now.Unix(), Paths: paths, Nets: nets, Crashes: crashes, Logs: logs})
		return string(b)
	}
	out := render()
	big := func() bool { return len(out) > MaxReport }
	for big() && len(logs) > 0 {
		logs = logs[max(1, len(logs)/2):]
		out = render()
	}
	if big() {
		for i := range crashes {
			crashes[i].Stack = trunc(crashes[i].Stack, 2048)
		}
		out = render()
	}
	for big() && len(crashes) > 0 {
		crashes = crashes[:len(crashes)-1]
		out = render()
	}
	for big() && len(paths) > 0 {
		paths = paths[:len(paths)-max(1, len(paths)/4)]
		out = render()
	}
	return out
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !validTail(s) {
		s = s[:len(s)-1]
	}
	return s
}

func validTail(s string) bool { return strings.ToValidUTF8(s, "") == s }

// ReportDue says whether the report of a subscription is due: once a day after the last try (a failure waits for the next day too), and
// soon after a crash (at most once an hour). last is the wall clock of the last try (zero = never).
func ReportDue(last, now time.Time, crashPending bool) bool {
	if last.IsZero() || now.Before(last) {
		return true
	}
	gap := now.Sub(last)
	return gap >= Day || (crashPending && gap >= CrashGap)
}

// ASNDue says whether the ISP of a network is asked now: never asked, or the last try (answered or not) was a day ago.
func ASNDue(rec *NetRecord, nowMs int64) bool {
	return rec == nil || rec.AsnTry == 0 || nowMs < rec.AsnTry || nowMs-rec.AsnTry >= Day.Milliseconds()
}

// Endpoint is the address a subscription's report goes to: its URL without query and fragment, a trailing slash removed, plus suffix
// ("/report" or "/asn").
func Endpoint(subURL, suffix string) string {
	b := strings.TrimSpace(subURL)
	if i := strings.IndexByte(b, '#'); i >= 0 {
		b = b[:i]
	}
	if i := strings.IndexByte(b, '?'); i >= 0 {
		b = b[:i]
	}
	return strings.TrimRight(b, "/") + suffix
}
