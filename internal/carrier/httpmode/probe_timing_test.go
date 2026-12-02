package httpmode

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier/ws"
	"hstun/internal/decoy"
	"hstun/internal/proto"
)

// Probe timing parity: a request that is not a valid tunnel request must get
// the decoy's answer in the time a request for a missing page takes. The test
// interleaves the requests (so machine drift hits every kind alike) over one
// keep-alive connection, and compares medians.
func TestProbeTimingMatchesMissingPage(t *testing.T) {
	key, _ := auth.Generate()
	kr, _ := auth.NewKeyring(key)
	other, _ := auth.Generate()
	site, err := decoy.New("", "timing-seed")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { c.Close() },
		IP:        func(*http.Request) string { return "192.0.2.1" },
		Allow:     func(string) bool { return true },
		Fail:      func(string) {},
		Path:      "/p",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	mux.Handle("/p/", http.StripPrefix("/p", srv.Handler()))
	mux.Handle("/p/ws", ws.Handler(func(c net.Conn, _ *http.Request) { c.Close() }))
	mux.Handle("/", http.HandlerFunc(decoy.NotFound))
	ts := httptest.NewServer(site.Wrap(mux))
	defer ts.Close()

	_, wrongV3, _ := proto.NewClientState(other, proto.ClientConfig{Carrier: proto.CarrierHTTP, Name: "x"})
	_, wrongV2, _ := proto.NewClientState(other, proto.ClientConfig{Carrier: proto.CarrierHTTP, Name: "x", Version: proto.HelloV2})
	// A hello under the right key id with a flipped MAC bit: the MAC check fails after the key is found.
	_, goodV3, _ := proto.NewClientState(key, proto.ClientConfig{Carrier: proto.CarrierHTTP, Name: "x"})
	badMac := append([]byte(nil), goodV3...)
	badMac[len(badMac)-1] ^= 1
	noise := make([]byte, len(wrongV3))
	_, _ = rand.Read(noise)
	sid := strings.Repeat("ab", 16)

	type probe struct {
		name   string
		method string
		path   string
		body   []byte
		hdr    map[string]string
	}
	probes := []probe{
		{"missing page", http.MethodPost, "/p/nope", []byte("x"), nil}, // reference: unknown path
		{"hello v3 unknown key id", http.MethodPost, "/p" + pathHello, wrongV3, nil},
		{"hello v2 wrong key", http.MethodPost, "/p" + pathHello, wrongV2, nil},
		{"hello v3 right id, bad MAC", http.MethodPost, "/p" + pathHello, badMac, nil},
		{"hello noise", http.MethodPost, "/p" + pathHello, noise, nil},
		{"auth unknown id", http.MethodPost, "/p" + pathAuth, make([]byte, 32), map[string]string{hdrCid: sid}},
		{"up unknown sid", http.MethodPost, "/p" + pathUp, []byte("x"), map[string]string{hdrSid: sid, hdrSeq: "1"}},
		{"down unknown sid", http.MethodPost, "/p" + pathDown, nil, map[string]string{hdrSid: sid, hdrAck: "0"}},
		{"GET hello", http.MethodGet, "/p" + pathHello, nil, nil},
		{"ws path, no upgrade", http.MethodGet, "/p/ws", nil, nil},
		// An upgrade attempt that is incomplete (bad version, bad key): the handler answers like a missing page.
		{"ws upgrade, bad version", http.MethodGet, "/p/ws", nil, map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "8", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}},
		{"ws upgrade, bad key", http.MethodGet, "/p/ws", nil, map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "short"}},
	}
	cl := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	do := func(p probe) time.Duration {
		var rd io.Reader
		if p.body != nil {
			rd = bytes.NewReader(p.body)
		}
		req, _ := http.NewRequest(p.method, ts.URL+p.path, rd)
		for k, v := range p.hdr {
			req.Header.Set(k, v)
		}
		t0 := time.Now()
		resp, err := cl.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		d := time.Since(t0)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: status %d, want the decoy's 404", p.name, resp.StatusCode)
		}
		return d
	}
	// Up to three rounds of 200 requests per kind; the test passes when one round
	// is within the margin (a loaded machine disturbs a round, a real timing
	// difference shows in every round).
	const n = 200
	round := func() [][]time.Duration {
		times := make([][]time.Duration, len(probes))
		for i := 0; i < n; i++ {
			for j, p := range probes {
				d := do(p)
				if i >= 10 { // warm-up
					times[j] = append(times[j], d)
				}
			}
		}
		return times
	}
	med := func(v []time.Duration) time.Duration {
		s := append([]time.Duration(nil), v...)
		sort.Slice(s, func(a, b int) bool { return s[a] < s[b] })
		return s[len(s)/2]
	}
	floor, rel := 40*time.Microsecond, time.Duration(3) // the margin: 40 us or 3/10 of the reference
	if raceOn {
		// The race detector slows the crypto several times, so under it the test only
		// catches gross differences; the strict comparison runs without -race.
		floor, rel = 500*time.Microsecond, 10
	}
	var fails []string
	for attempt := 0; attempt < 3; attempt++ {
		times := round()
		ref := med(times[0])
		fails = fails[:0]
		for j := 1; j < len(probes); j++ {
			m := med(times[j])
			diff := m - ref
			if diff < 0 {
				diff = -diff
			}
			t.Logf("round %d: %-28s median %v (missing page %v, diff %v)", attempt, probes[j].name, m, ref, diff)
			// Loopback requests take about 60 us; a fast rejection or a visible crypto path would
			// show as tens of us to ms. The margin is the floor or 30 %, whichever is larger.
			if diff > max(floor, ref*rel/10) {
				fails = append(fails, fmt.Sprintf("%s: median %v against %v for a missing page", probes[j].name, m, ref))
			}
		}
		if len(fails) == 0 {
			return
		}
	}
	for _, f := range fails {
		t.Error(f)
	}
}
