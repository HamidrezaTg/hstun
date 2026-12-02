package cfprobe

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func qr(factor, label, dir string, cut bool, thr int64, mut func(*Result)) Result {
	r := Result{Exp: "B", Name: "quick", Dir: dir, V: Variant{Factor: factor, Label: label, ALPN: "http/1.1"}, Cut: cut, Threshold: thr, Outcome: "ok", ALPN: "http/1.1"}
	if cut {
		r.Outcome, r.Mode = "blackhole", "blackhole"
	}
	if factor == "fp" {
		r.V.Fingerprint = label
	}
	if factor == "edge" {
		r.V.Edge = label
	}
	if mut != nil {
		mut(&r)
	}
	return r
}

func TestReportConclusions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.jsonl")
	// 24 hourly runs (UTC): down cut 48 KB +- jitter, up cut 20 KB; firefox is not cut; one edge moves the cut
	for h := 0; h < 24; h++ {
		j := int64(h%3) * 512
		res := []Result{
			qr("base", "", "down", true, 48<<10+j, nil), qr("base", "", "up", true, 20<<10+j, nil),
			qr("fp", "firefox", "down", false, 256<<10, nil),
			qr("fp", "go", "down", true, 48<<10, nil),
			qr("edge", "104.16.0.1", "down", true, 120<<10, nil),
			qr("sni", "other.example", "down", true, 48<<10, nil),
			{Exp: "C", Name: "idle", V: Variant{Factor: "base"}, Metrics: map[string]float64{"idle_s": 15}, Outcome: "ok"},
			{Exp: "C", Name: "idle", V: Variant{Factor: "base"}, Metrics: map[string]float64{"idle_s": 60}, Cut: true, Mode: "blackhole", Outcome: "blackhole"},
			{Exp: "C", Name: "lifetime", V: Variant{Factor: "base"}, Metrics: map[string]float64{"pre_bytes": 0, "alive_s": 25}, Cut: true, Mode: "blackhole", Outcome: "blackhole"},
			{Exp: "C", Name: "lifetime", V: Variant{Factor: "base"}, Metrics: map[string]float64{"pre_bytes": 16384, "alive_s": 10}, Cut: true, Mode: "blackhole", Outcome: "blackhole"},
			{Exp: "D", Name: "rate", Metrics: map[string]float64{"k": 5, "attempts": 100, "ok": 100, "median_ms": 80, "before_median_ms": 80, "after_median_ms": 85}},
			{Exp: "D", Name: "rate", Metrics: map[string]float64{"k": 40, "attempts": 800, "ok": 400, "fail": 400, "timeouts": 400, "median_ms": 90, "before_median_ms": 80, "after_median_ms": 900}},
			{Exp: "B", Name: "front", V: Variant{Factor: "front", Label: "www.cloudflare.com"}, Outcome: "http_403"},
		}
		if err := Append(path, &Record{Schema: 1, Start: time.Date(2026, 12, 1, h, 10, 0, 0, time.UTC), Results: res}); err != nil {
			t.Fatal(err)
		}
	}
	// a torn last line is skipped
	appendRaw(t, path, `{"schema":1,"start":"2026-12`)
	recs, bad, err := LoadRecords(path)
	if err != nil || len(recs) != 24 || bad != 1 {
		t.Fatalf("load: %d recs, %d bad, %v", len(recs), bad, err)
	}
	s := Summarize(recs, IranOffset)
	var buf bytes.Buffer
	s.WriteText(&buf)
	out := buf.String()
	for _, want := range []string{
		"Downloading on one connection stops after a median of 48.",
		"Uploading on one connection stops after a median of 20.",
		"TLS fingerprint \"firefox\": the down transfer was NOT cut",
		"Edge IP \"104.16.0.1\" moves the down cut to 120.0 KB",
		"The cut did not depend on SNI",
		"No time-of-day pattern in the down cut across 24 different hours",
		"An idle gap of 60s killed the connection in 24 of 24 run(s).",
		"An idle gap of 15s did not kill the connection",
		"cut sooner than a fresh one",
		"Opening 40 new TLS connections per second: 50% failed",
		"a temporary penalty",
		"New connections were fine up to 5 per second.",
		"SNI www.cloudflare.com with our Host: HTTP 403 (24 run(s))",
		"blackhole: 24",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestReportHourDependence(t *testing.T) {
	var recs []Record
	for h := 0; h < 24; h++ {
		thr := int64(48 << 10)
		if h >= 12 && h < 18 { // evening: the path is tighter
			thr = 16 << 10
		}
		recs = append(recs, Record{Schema: 1, Start: time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC), Results: []Result{qr("base", "", "down", true, thr, nil)}})
	}
	s := Summarize(recs, 0)
	if !strings.Contains(strings.Join(s.Conclusions, "\n"), "varies with the time of day") {
		t.Errorf("no hour dependence found: %v", s.Conclusions)
	}
}

func TestRunWritesRecordWithoutSecrets(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, 20<<10, 48<<10, false)
	cfg := testConfig(t, edge, ca)
	cfg.Exps = []string{"A", "B"}
	cfg.Fingerprints = []string{"chrome"}
	cfg.QuickBytes = 64 << 10
	cfg.Budget = 8 << 20
	cfg.Version = "test"
	cfg.Seed = 3
	rec, err := runWithEdge(t, cfg, edge)
	if err != nil {
		t.Fatal(err)
	}
	if rec.SpentBytes > cfg.Budget || rec.Target != "localhost" || len(rec.Results) == 0 {
		t.Fatalf("record: spent %d target %q results %d", rec.SpentBytes, rec.Target, len(rec.Results))
	}
	path := filepath.Join(t.TempDir(), "out.jsonl")
	if err := Append(path, rec); err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, path)
	if strings.Contains(raw, cfg.Path) || strings.Contains(raw, string(cfg.Key)) {
		t.Error("the record contains the secret path or key")
	}
}

func TestRunNeedsResponder(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, -1, -1, false)
	cfg := testConfig(t, edge, ca)
	cfg.Key = []byte("wrong-key-wrong-key-wrong-key-xx")
	if _, err := runWithEdge(t, cfg, edge); err == nil || !strings.Contains(err.Error(), "cfprobe is off") {
		t.Errorf("err = %v", err)
	}
}

func TestRepeatAppendsAndStops(t *testing.T) {
	origin, ca := startResponder(t)
	edge, _ := cutProxy(t, origin, -1, -1, false)
	cfg := testConfig(t, edge, ca)
	cfg.Exps = []string{"A"}
	cfg.MaxBytes = 32 << 10
	cfg.Budget = 4 << 20
	path := filepath.Join(t.TempDir(), "rep.jsonl")
	n := 0
	cfg.Dial = edge
	Repeat(t.Context(), cfg, 700*time.Millisecond, 1500*time.Millisecond, path, func(r *Record, err error) {
		if err != nil {
			t.Error(err)
		}
		n++
	})
	recs, _, err := LoadRecords(path)
	if err != nil || len(recs) != n || n < 2 || n > 3 {
		t.Errorf("runs %d, records %d, %v", n, len(recs), err)
	}
}
