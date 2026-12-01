//go:build linux

package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLatencyMeasuresTheExitAndReportsDeadOnes(t *testing.T) {
	code := exitFor(t)
	var r struct {
		MS    float64 `json:"ms"`
		OK    int     `json:"ok"`
		Tries int     `json:"tries"`
		Addr  string  `json:"addr"`
		Error string  `json:"error"`
	}
	if err := json.Unmarshal([]byte(Latency(profileJSON(t, map[string]any{"code": code}), nil)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || r.OK != r.Tries || r.Tries != latencyTries || r.MS <= 0 {
		t.Fatalf("latency of a live exit: %+v", r)
	}

	// an edge list where the only address refuses: no answer, an error, ms 0
	r.MS, r.Error = 0, ""
	if err := json.Unmarshal([]byte(Latency(profileJSON(t, map[string]any{"code": code, "connect": "127.0.0.1:1"}), nil)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error == "" || r.MS != 0 || r.OK != 0 {
		t.Fatalf("latency of a dead edge: %+v", r)
	}

	// a bad code is an error, not a panic
	if err := json.Unmarshal([]byte(Latency(`{"code":"x"}`, nil)), &r); err != nil || r.Error == "" {
		t.Fatalf("bad code: %+v %v", r, err)
	}
}

func TestParseExitInfo(t *testing.T) {
	good := `{"success":true,"ip":"203.0.113.7","country":"Finland","country_code":"fi"}`
	out, err := parseExitInfo([]byte(good))
	if err != nil || out != `{"code":"FI","country":"Finland","ip":"203.0.113.7"}` {
		t.Fatalf("good answer: %q %v", out, err)
	}
	// an odd country code is dropped, the address stays
	out, err = parseExitInfo([]byte(`{"ip":"2001:db8::1","country":"X","country_code":"<script>"}`))
	if err != nil || !strings.Contains(out, `"code":""`) || !strings.Contains(out, `2001:db8::1`) {
		t.Fatalf("odd code: %q %v", out, err)
	}
	for _, bad := range []string{`{"success":false,"ip":"203.0.113.7"}`, `{"ip":"not an ip"}`, `<html>`, ``} {
		if _, err := parseExitInfo([]byte(bad)); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestExitInfoVia(t *testing.T) {
	var answer = `{"success":true,"ip":"198.51.100.4","country":"Germany","country_code":"DE"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, answer) }))
	defer srv.Close()
	dial := func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	out, err := exitInfoVia(context.Background(), dial, srv.URL)
	if err != nil || !strings.Contains(out, `"code":"DE"`) {
		t.Fatalf("exitInfoVia = %q, %v", out, err)
	}
	answer = `{"success":false}`
	if _, err := exitInfoVia(context.Background(), dial, srv.URL); err == nil {
		t.Fatal("a failed lookup was accepted")
	}
	if _, err := ExitInfo(); err == nil {
		t.Fatal("ExitInfo without a tunnel should fail")
	}
}

func TestExitInfoThroughTheTunnelAndByteCounters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"success":true,"ip":"203.0.113.9","country":"Finland","country_code":"FI"}`)
	}))
	defer srv.Close()
	old := exitInfoURL
	exitInfoURL = srv.URL
	defer func() { exitInfoURL = old }()

	code := exitFor(t)
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": freePort(t)}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	out, err := ExitInfo()
	if err != nil || !strings.Contains(out, `"code":"FI"`) || !strings.Contains(out, "203.0.113.9") {
		t.Fatalf("ExitInfo = %q, %v", out, err)
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(Stats()), &m)
	if d, _ := m["bytes_down"].(float64); d <= 0 {
		t.Fatalf("no bytes_down counted: %v", m)
	}
	if u, _ := m["bytes_up"].(float64); u <= 0 {
		t.Fatalf("no bytes_up counted: %v", m)
	}
}
