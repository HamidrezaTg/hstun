package cfprobe

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// IranOffset is Iran's UTC offset (no daylight saving since 2022), the default
// clock of the by-hour tables.
const IranOffset = 3*time.Hour + 30*time.Minute

// LoadRecords reads a JSONL results file. Lines that do not parse (a run cut
// off by a reboot) are skipped and counted.
func LoadRecords(path string) (recs []Record, bad int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	return ReadRecords(f)
}

// ReadRecords is LoadRecords for a reader.
func ReadRecords(r io.Reader) (recs []Record, bad int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec Record
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Schema == 0 {
			bad++
			continue
		}
		recs = append(recs, rec)
	}
	return recs, bad, sc.Err()
}

// Stat summarises the thresholds of one group (bytes). Only measurements that
// were cut have a threshold; the others count in N and not in Cuts.
type Stat struct {
	N      int     `json:"n"`
	Cuts   int     `json:"cuts"`
	Median float64 `json:"median"`
	P25    float64 `json:"p25"`
	P75    float64 `json:"p75"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
}

func (s Stat) rate() float64 {
	if s.N == 0 {
		return 0
	}
	return float64(s.Cuts) / float64(s.N)
}

func quantile(s []float64, q float64) float64 {
	if len(s) == 0 {
		return math.NaN()
	}
	i := q * float64(len(s)-1)
	lo := int(math.Floor(i))
	hi := min(lo+1, len(s)-1)
	return s[lo] + (s[hi]-s[lo])*(i-float64(lo))
}

type acc struct {
	n    int
	vals []float64
}

func (a *acc) add(r Result) {
	a.n++
	if r.Cut && r.Threshold >= 0 {
		a.vals = append(a.vals, float64(r.Threshold))
	}
}

func (a *acc) stat() Stat {
	s := Stat{N: a.n, Cuts: len(a.vals)}
	if len(a.vals) == 0 {
		return s
	}
	v := append([]float64(nil), a.vals...)
	sort.Float64s(v)
	s.Median, s.P25, s.P75, s.Min, s.Max = quantile(v, .5), quantile(v, .25), quantile(v, .75), v[0], v[len(v)-1]
	return s
}

// Group is one row of a table.
type Group struct {
	Key  string `json:"key"`
	Stat Stat   `json:"stat"`
}

// Table is the thresholds of one direction grouped by one dimension.
type Table struct {
	Dim   string  `json:"dim"`
	Dir   string  `json:"dir"`
	Rows  []Group `json:"rows"`
	Order []string
}

// RateRow is one connection-rate level over all runs.
type RateRow struct {
	K            int     `json:"k"`
	Runs         int     `json:"runs"`
	FailShare    float64 `json:"fail_share"`
	TimeoutShare float64 `json:"timeout_share"`
	MedianMs     float64 `json:"median_ms"`
	BeforeMs     float64 `json:"before_ms"`
	AfterMs      float64 `json:"after_ms"`
	SlowerAfter  int     `json:"slower_after_runs"`
}

// TimeRow is one idle length or lifetime kind over all runs.
type TimeRow struct {
	Key     string  `json:"key"`
	N       int     `json:"n"`
	Cuts    int     `json:"cuts"`
	MedianS float64 `json:"median_alive_s,omitempty"`
	Modes   map[string]int
}

// Summary is everything `report` computes.
type Summary struct {
	Runs        int                       `json:"runs"`
	First, Last time.Time                 `json:"-"`
	Tables      []Table                   `json:"tables"`
	Modes       map[string][]string       `json:"modes"` // dir -> "mode: n"
	Idle        []TimeRow                 `json:"idle"`
	Life        []TimeRow                 `json:"life"`
	Rate        []RateRow                 `json:"rate"`
	Front       map[string]int            `json:"front"`
	Handshakes  map[string]map[string]int `json:"handshakes"` // sni -> outcome -> n
	Conclusions []string                  `json:"conclusions"`
	Bad         int                       `json:"bad_lines"`
	cum         map[string]*acc
}

func isThreshold(r Result) bool { return r.Name == "threshold" || r.Name == "quick" }

// label is how a result is named inside a dimension.
func label(dim string, r Result) string {
	v := r.V
	switch dim {
	case "sni":
		if v.Factor == "base" {
			return "(our name)"
		}
		return v.Label
	case "fp":
		if v.Factor == "base" {
			return "(default)"
		}
		return v.Fingerprint
	case "alpn":
		if r.ALPN != "" {
			return r.ALPN
		}
		return v.ALPN
	case "edge":
		if v.Factor == "base" {
			return "(default)"
		}
		return v.Edge
	}
	if v.Factor == "base" {
		return "(base)"
	}
	return v.Label
}

var dims = []string{"sni", "fp", "alpn", "edge", "shape", "record", "seg", "nodelay", "pace", "ws"}

// Summarize computes the tables and the plain-language conclusions. tz is the
// clock of the by-hour table.
func Summarize(recs []Record, tz time.Duration) *Summary {
	s := &Summary{Runs: len(recs), Modes: map[string][]string{}, Front: map[string]int{}, Handshakes: map[string]map[string]int{}}
	byHour := map[string]map[int]*acc{}
	byDim := map[string]map[string]map[string]*acc{} // dim -> dir -> label -> acc
	overall := map[string]*acc{}
	modes := map[string]map[string]int{}
	cum := map[string]*acc{}
	idle := map[string]*TimeRow{}
	life := map[string]*TimeRow{}
	type rateAcc struct {
		runs          int
		att, fail, to float64
		med, bef, aft []float64
		slower        int
	}
	rates := map[int]*rateAcc{}
	for _, rec := range recs {
		if s.First.IsZero() || rec.Start.Before(s.First) {
			s.First = rec.Start
		}
		if rec.Start.After(s.Last) {
			s.Last = rec.Start
		}
		hour := rec.Start.Add(tz).UTC().Hour()
		for _, r := range rec.Results {
			switch {
			case isThreshold(r) && r.Dir != "" && r.Outcome != "" && (r.Cut || r.Outcome == "ok"):
				if overall[r.Dir] == nil {
					overall[r.Dir] = &acc{}
				}
				if r.V.Factor == "base" {
					overall[r.Dir].add(r)
					if byHour[r.Dir] == nil {
						byHour[r.Dir] = map[int]*acc{}
					}
					if byHour[r.Dir][hour] == nil {
						byHour[r.Dir][hour] = &acc{}
					}
					byHour[r.Dir][hour].add(r)
					if r.Cut {
						if modes[r.Dir] == nil {
							modes[r.Dir] = map[string]int{}
						}
						modes[r.Dir][r.Mode]++
					}
				}
				for _, d := range dims {
					if r.V.Factor != d && r.V.Factor != "base" {
						continue
					}
					if byDim[d] == nil {
						byDim[d] = map[string]map[string]*acc{}
					}
					if byDim[d][r.Dir] == nil {
						byDim[d][r.Dir] = map[string]*acc{}
					}
					l := label(d, r)
					if byDim[d][r.Dir][l] == nil {
						byDim[d][r.Dir][l] = &acc{}
					}
					byDim[d][r.Dir][l].add(r)
				}
			case r.Name == "cumulative" && (r.Cut || r.Outcome == "ok"):
				if cum[r.Dir] == nil {
					cum[r.Dir] = &acc{}
				}
				cum[r.Dir].add(r)
			case r.Name == "idle":
				k := fmt.Sprintf("%gs", r.Metrics["idle_s"])
				row := idle[k]
				if row == nil {
					row = &TimeRow{Key: k, Modes: map[string]int{}}
					idle[k] = row
				}
				if r.Outcome == "ok" || r.Cut {
					row.N++
					if r.Cut {
						row.Cuts++
						row.Modes[r.Mode]++
					}
				}
			case r.Name == "lifetime" || r.Name == "lifetime_echo":
				k := r.Name
				if r.Name == "lifetime" {
					if r.Metrics["pre_bytes"] > 0 {
						k = "lifetime after earlier traffic"
					} else {
						k = "lifetime, fresh connection"
					}
				} else {
					k = "lifetime, full-duplex echo"
				}
				row := life[k]
				if row == nil {
					row = &TimeRow{Key: k, Modes: map[string]int{}}
					life[k] = row
				}
				if r.Outcome == "ok" || r.Cut {
					row.N++
					if r.Cut {
						row.Cuts++
						row.Modes[r.Mode]++
						row.MedianS += r.Metrics["alive_s"] // summed, divided below
					}
				}
			case r.Name == "rate":
				k := int(r.Metrics["k"])
				a := rates[k]
				if a == nil {
					a = &rateAcc{}
					rates[k] = a
				}
				a.runs++
				a.att += r.Metrics["attempts"]
				a.fail += r.Metrics["fail"]
				a.to += r.Metrics["timeouts"]
				if m := r.Metrics["median_ms"]; m >= 0 {
					a.med = append(a.med, m)
				}
				b, af := r.Metrics["before_median_ms"], r.Metrics["after_median_ms"]
				if b >= 0 {
					a.bef = append(a.bef, b)
				}
				if af >= 0 {
					a.aft = append(a.aft, af)
				}
				if (b > 0 && af > 2*b && af-b > 100) || r.Metrics["after_fail"] > r.Metrics["before_fail"]+1 {
					a.slower++
				}
			case r.Name == "front":
				s.Front[fmt.Sprintf("SNI %s with our Host: %s", r.V.Label, frontAnswer(r))]++
			case r.Name == "handshake":
				l := r.V.Label
				if s.Handshakes[l] == nil {
					s.Handshakes[l] = map[string]int{}
				}
				s.Handshakes[l][r.Outcome]++
			}
		}
	}
	for dir, m := range modes {
		var parts []string
		for mode, n := range m {
			parts = append(parts, fmt.Sprintf("%s: %d", mode, n))
		}
		sort.Strings(parts)
		s.Modes[dir] = parts
	}
	for _, dir := range []string{"down", "up"} {
		if a := overall[dir]; a != nil {
			s.Tables = append(s.Tables, Table{Dim: "overall", Dir: dir, Rows: []Group{{Key: "all", Stat: a.stat()}}})
		}
		if h := byHour[dir]; h != nil {
			t := Table{Dim: "hour", Dir: dir}
			for hr := 0; hr < 24; hr++ {
				if a := h[hr]; a != nil {
					t.Rows = append(t.Rows, Group{Key: fmt.Sprintf("%02d:00", hr), Stat: a.stat()})
				}
			}
			s.Tables = append(s.Tables, t)
		}
		for _, d := range dims {
			if m := byDim[d][dir]; len(m) > 1 || (len(m) == 1 && m["(base)"] == nil && m["(our name)"] == nil && m["(default)"] == nil) {
				t := Table{Dim: d, Dir: dir}
				var keys []string
				for k := range m {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					t.Rows = append(t.Rows, Group{Key: k, Stat: m[k].stat()})
				}
				s.Tables = append(s.Tables, t)
			}
		}
	}
	for _, m := range []map[string]*TimeRow{idle, life} {
		var keys []string
		for k := range m {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			var a, b float64
			fmt.Sscanf(keys[i], "%fs", &a)
			fmt.Sscanf(keys[j], "%fs", &b)
			if a != b {
				return a < b
			}
			return keys[i] < keys[j]
		})
		for _, k := range keys {
			row := *m[k]
			if row.Cuts > 0 {
				row.MedianS /= float64(row.Cuts)
			}
			if strings.HasPrefix(k, "lifetime") {
				s.Life = append(s.Life, row)
			} else {
				s.Idle = append(s.Idle, row)
			}
		}
	}
	var ks []int
	for k := range rates {
		ks = append(ks, k)
	}
	sort.Ints(ks)
	for _, k := range ks {
		a := rates[k]
		row := RateRow{K: k, Runs: a.runs, SlowerAfter: a.slower, MedianMs: median(a.med), BeforeMs: median(a.bef), AfterMs: median(a.aft)}
		if a.att > 0 {
			row.FailShare, row.TimeoutShare = a.fail/a.att, a.to/a.att
		}
		s.Rate = append(s.Rate, row)
	}
	s.cum = cum
	s.conclude(overall, byHour, byDim)
	return s
}

func frontAnswer(r Result) string {
	switch {
	case r.Outcome == "ok":
		return "served (HTTP 200)"
	case strings.HasPrefix(r.Outcome, "http_"):
		return "HTTP " + strings.TrimPrefix(r.Outcome, "http_")
	case r.Outcome == "tls_error", r.Outcome == "dial_error":
		return "TLS handshake failed"
	}
	return r.Outcome
}

func kb(b float64) string {
	if b >= 1<<20 {
		return fmt.Sprintf("%.1f MB", b/(1<<20))
	}
	return fmt.Sprintf("%.1f KB", b/1024)
}

func (s *Summary) conclude(overall map[string]*acc, byHour map[string]map[int]*acc, byDim map[string]map[string]map[string]*acc) {
	say := func(f string, a ...any) { s.Conclusions = append(s.Conclusions, fmt.Sprintf(f, a...)) }
	if s.Runs == 0 {
		say("The file has no complete runs.")
		return
	}
	say("%d run(s) between %s and %s UTC.", s.Runs, s.First.UTC().Format("2006-01-02 15:04"), s.Last.UTC().Format("2006-01-02 15:04"))
	for _, dir := range []string{"down", "up"} {
		a := overall[dir]
		word := map[string]string{"down": "Downloading", "up": "Uploading"}[dir]
		if a == nil {
			say("%s: no usable measurement.", word)
			continue
		}
		st := a.stat()
		switch {
		case st.Cuts == 0:
			say("%s: no cut was seen in %d measurement(s) on the baseline connection.", word, st.N)
		default:
			mode := ""
			if len(s.Modes[dir]) > 0 {
				mode = " It ends as " + strings.Join(s.Modes[dir], ", ") + " (blackhole = silently swallowed, reset = connection reset, closed = clean close)."
			}
			say("%s on one connection stops after a median of %s (middle half %s to %s, extremes %s to %s); the cut hit %d of %d baseline measurements.%s",
				word, kb(st.Median), kb(st.P25), kb(st.P75), kb(st.Min), kb(st.Max), st.Cuts, st.N, mode)
		}
	}
	for _, dir := range []string{"down", "up"} {
		if a := s.cum[dir]; a != nil && len(a.vals) > 0 {
			st := a.stat()
			say("Sending many small requests on ONE connection (%s) also stops: after a median of %s in total, so the budget is per connection, not per response.", dir, kb(st.Median))
		}
	}
	// dependence on each factor
	base := map[string]Stat{}
	for _, dir := range []string{"down", "up"} {
		if a := overall[dir]; a != nil {
			base[dir] = a.stat()
		}
	}
	for _, d := range dims {
		changed := false
		seen := 0
		for _, dir := range []string{"down", "up"} {
			b, ok := base[dir]
			if !ok || b.Cuts == 0 {
				continue
			}
			var keys []string
			for k := range byDim[d][dir] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				st := byDim[d][dir][k].stat()
				if strings.HasPrefix(k, "(") {
					continue
				}
				seen++
				switch {
				case st.N > 0 && st.Cuts == 0:
					say("%s %q: the %s transfer was NOT cut (%d measurement(s)); the baseline is cut at %s.", dimName(d), k, dir, st.N, kb(b.Median))
					changed = true
				case st.Cuts > 0 && math.Abs(st.Median-b.Median) > 0.3*b.Median:
					say("%s %q moves the %s cut to %s (baseline %s).", dimName(d), k, dir, kb(st.Median), kb(b.Median))
					changed = true
				}
			}
		}
		if seen > 0 && !changed {
			say("The cut did not depend on %s: every variant tried was cut at about the baseline size.", dimName(d))
		}
	}
	// hour of day
	for _, dir := range []string{"down", "up"} {
		h := byHour[dir]
		var hrs []int
		for hr, a := range h {
			if len(a.vals) > 0 {
				hrs = append(hrs, hr)
			}
		}
		sort.Ints(hrs)
		b, ok := base[dir]
		if len(hrs) < 3 || !ok || b.Cuts == 0 {
			continue
		}
		lo, hi := hrs[0], hrs[0]
		var lov, hiv = math.Inf(1), math.Inf(-1)
		for _, hr := range hrs {
			m := h[hr].stat().Median
			if m < lov {
				lov, lo = m, hr
			}
			if m > hiv {
				hiv, hi = m, hr
			}
		}
		if hiv-lov > 0.3*b.Median {
			say("The %s cut varies with the time of day: lowest around %02d:00 (%s), highest around %02d:00 (%s), local time of the report.", dir, lo, kb(lov), hi, kb(hiv))
		} else {
			say("No time-of-day pattern in the %s cut across %d different hours (medians within 30%%).", dir, len(hrs))
		}
	}
	// time-based
	for _, r := range s.Idle {
		if r.N == 0 {
			continue
		}
		if r.Cuts == 0 {
			say("An idle gap of %s did not kill the connection (%d run(s)).", r.Key, r.N)
		} else {
			say("An idle gap of %s killed the connection in %d of %d run(s).", r.Key, r.Cuts, r.N)
		}
	}
	for _, r := range s.Life {
		if r.N == 0 {
			continue
		}
		if r.Cuts == 0 {
			say("%s: the connection lived the whole trickle (%d run(s)).", capital(r.Key), r.N)
		} else {
			say("%s: cut in %d of %d run(s), after a median of %.0f s.", capital(r.Key), r.Cuts, r.N, r.MedianS)
		}
	}
	var fresh, warm *TimeRow
	for i := range s.Life {
		switch s.Life[i].Key {
		case "lifetime, fresh connection":
			fresh = &s.Life[i]
		case "lifetime after earlier traffic":
			warm = &s.Life[i]
		}
	}
	if fresh != nil && warm != nil && fresh.N > 0 && warm.N > 0 {
		switch {
		case warm.Cuts > 0 && fresh.Cuts == 0, warm.Cuts > 0 && warm.MedianS < 0.7*fresh.MedianS:
			say("A connection that had already moved data was cut sooner than a fresh one.")
		default:
			say("A connection that had already moved data lived as long as a fresh one.")
		}
	}
	// connection rate
	maxOK := 0
	for _, r := range s.Rate {
		if r.FailShare < 0.05 {
			maxOK = max(maxOK, r.K)
		}
		if r.FailShare >= 0.05 {
			say("Opening %d new TLS connections per second: %.0f%% failed (%.0f%% by timeout).", r.K, 100*r.FailShare, 100*r.TimeoutShare)
		}
		if r.SlowerAfter > 0 {
			say("After %d connections/s this host's handshakes were slower or failing in %d of %d run(s): a temporary penalty (before %.0f ms, after %.0f ms).", r.K, r.SlowerAfter, r.Runs, r.BeforeMs, r.AfterMs)
		}
	}
	if len(s.Rate) > 0 {
		if maxOK == s.Rate[len(s.Rate)-1].K {
			say("No connection-rate limit up to %d new connections per second.", maxOK)
		} else if maxOK > 0 {
			say("New connections were fine up to %d per second.", maxOK)
		}
	}
	var fk []string
	for k := range s.Front {
		fk = append(fk, k)
	}
	sort.Strings(fk)
	for _, k := range fk {
		say("%s (%d run(s)).", k, s.Front[k])
	}
	var hk []string
	for k := range s.Handshakes {
		hk = append(hk, k)
	}
	sort.Strings(hk)
	for _, name := range hk {
		m := s.Handshakes[name]
		var ok, bad int
		var how []string
		for o, n := range m {
			if o == "ok" {
				ok += n
			} else {
				bad += n
				how = append(how, fmt.Sprintf("%s %d", o, n))
			}
		}
		sort.Strings(how)
		if bad == 0 {
			say("TLS handshake with SNI %s: always completed (%d).", name, ok)
		} else {
			say("TLS handshake with SNI %s: completed %d, failed %d (%s).", name, ok, bad, strings.Join(how, ", "))
		}
	}
}

func dimName(d string) string {
	return map[string]string{"sni": "SNI", "fp": "TLS fingerprint", "alpn": "ALPN", "edge": "Edge IP", "shape": "Request shape",
		"record": "TLS record size", "seg": "TCP segment size", "nodelay": "Nagle", "pace": "Pacing", "ws": "WebSocket"}[d]
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// WriteText prints the summary: conclusions first, then the tables.
func (s *Summary) WriteText(w io.Writer) {
	fmt.Fprintln(w, "Conclusions")
	for _, c := range s.Conclusions {
		fmt.Fprintln(w, " -", c)
	}
	if s.Bad > 0 {
		fmt.Fprintf(w, " - %d line(s) of the file could not be read and were skipped.\n", s.Bad)
	}
	for _, t := range s.Tables {
		fmt.Fprintf(w, "\nCut size, %s, by %s (bytes through before the cut)\n", t.Dir, t.Dim)
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  \tn\tcut\tmedian\tmiddle half\trange")
		for _, r := range t.Rows {
			st := r.Stat
			if st.Cuts == 0 {
				fmt.Fprintf(tw, "  %s\t%d\t0\tno cut\t\t\n", r.Key, st.N)
				continue
			}
			fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\t%s - %s\t%s - %s\n", r.Key, st.N, st.Cuts, kb(st.Median), kb(st.P25), kb(st.P75), kb(st.Min), kb(st.Max))
		}
		tw.Flush()
	}
	if len(s.Idle)+len(s.Life) > 0 {
		fmt.Fprintln(w, "\nTime-based")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  test\tn\tcut\tmedian alive")
		for _, r := range append(append([]TimeRow{}, s.Idle...), s.Life...) {
			med := ""
			if r.Cuts > 0 && r.MedianS > 0 {
				med = fmt.Sprintf("%.0f s", r.MedianS)
			}
			name := r.Key
			if !strings.HasPrefix(name, "lifetime") {
				name = "idle " + name
			}
			fmt.Fprintf(tw, "  %s\t%d\t%d\t%s\n", name, r.N, r.Cuts, med)
		}
		tw.Flush()
	}
	if len(s.Rate) > 0 {
		fmt.Fprintln(w, "\nNew connections per second (handshakes only)")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "  per s\truns\tfailed\ttimeouts\thandshake median\tbefore\tafter\tslower after")
		for _, r := range s.Rate {
			fmt.Fprintf(tw, "  %d\t%d\t%.0f%%\t%.0f%%\t%.0f ms\t%.0f ms\t%.0f ms\t%d\n", r.K, r.Runs, 100*r.FailShare, 100*r.TimeoutShare, r.MedianMs, r.BeforeMs, r.AfterMs, r.SlowerAfter)
		}
		tw.Flush()
	}
}

// Report loads path and writes the report (text, or JSON with asJSON).
func Report(w io.Writer, path string, tz time.Duration, asJSON bool) error {
	recs, bad, err := LoadRecords(path)
	if err != nil {
		return err
	}
	s := Summarize(recs, tz)
	s.Bad = bad
	if asJSON {
		return json.NewEncoder(w).Encode(s)
	}
	s.WriteText(w)
	return nil
}
