package responder

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

var testKey = bytes.Repeat([]byte{7}, 32)

func start(t *testing.T, mut func(*Config)) (*httptest.Server, *Handler) {
	t.Helper()
	cfg := Config{Prefix: "/s3cret/cfprobe", Keys: [][]byte{testKey}}
	if mut != nil {
		mut(&cfg)
	}
	h := New(cfg)
	mux := http.NewServeMux()
	mux.Handle("/s3cret/cfprobe/", h)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s, h
}

func do(t *testing.T, s *httptest.Server, key []byte, method, uri string, body io.Reader) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, s.URL+uri, body)
	if key != nil {
		req.Header.Set(Header, Sign(key, method, uri, time.Now()))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestAuthAndDecoy(t *testing.T) {
	s, _ := start(t, nil)
	good := do(t, s, testKey, "GET", "/s3cret/cfprobe/down?n=5000&id=a", nil)
	b, _ := io.ReadAll(good.Body)
	good.Body.Close()
	if good.StatusCode != 200 || len(b) != 5000 {
		t.Fatalf("authed down: %d, %d bytes", good.StatusCode, len(b))
	}
	// no header, wrong key, wrong uri signed, replay, outside prefix: all the plain 404
	cases := map[string]*http.Response{
		"none":  do(t, s, nil, "GET", "/s3cret/cfprobe/down?n=10", nil),
		"wrong": do(t, s, bytes.Repeat([]byte{1}, 32), "GET", "/s3cret/cfprobe/down?n=10", nil),
	}
	req, _ := http.NewRequest("GET", s.URL+"/s3cret/cfprobe/down?n=99999", nil)
	req.Header.Set(Header, Sign(testKey, "GET", "/s3cret/cfprobe/down?n=10", time.Now()))
	cases["tampered"], _ = http.DefaultClient.Do(req)
	req, _ = http.NewRequest("GET", s.URL+"/s3cret/cfprobe/ping", nil)
	req.Header.Set(Header, Sign(testKey, "GET", "/s3cret/cfprobe/ping", time.Now().Add(-time.Hour)))
	cases["stale"], _ = http.DefaultClient.Do(req)
	req, _ = http.NewRequest("GET", s.URL+"/s3cret/cfprobe/ping", nil)
	hv := Sign(testKey, "GET", "/s3cret/cfprobe/ping", time.Now())
	req.Header.Set(Header, hv)
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 200 {
		t.Fatalf("first use: %d", r.StatusCode)
	}
	req, _ = http.NewRequest("GET", s.URL+"/s3cret/cfprobe/ping", nil)
	req.Header.Set(Header, hv)
	cases["replay"], _ = http.DefaultClient.Do(req)
	cases["other"] = do(t, s, testKey, "GET", "/s3cret/cfprobe/nope", nil)
	for name, r := range cases {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 404 || !bytes.Contains(b, []byte("not found")) {
			t.Errorf("%s: status %d body %q, want the plain 404", name, r.StatusCode, b)
		}
	}
}

func TestUpReportsReceived(t *testing.T) {
	s, _ := start(t, nil)
	r := do(t, s, testKey, "POST", "/s3cret/cfprobe/up?n=3000&id=u1", bytes.NewReader(make([]byte, 3000)))
	var rep Report
	_ = json.NewDecoder(r.Body).Decode(&rep)
	r.Body.Close()
	if rep.Received != 3000 || rep.End != "complete" {
		t.Fatalf("report %+v", rep)
	}
	r = do(t, s, testKey, "GET", "/s3cret/cfprobe/report?id=u1", nil)
	var rep2 Report
	_ = json.NewDecoder(r.Body).Decode(&rep2)
	r.Body.Close()
	if rep2.Received != 3000 {
		t.Fatalf("stored report %+v", rep2)
	}
}

func TestUpStallIsReported(t *testing.T) {
	s, _ := start(t, nil)
	pr, pw := io.Pipe()
	go func() { _, _ = pw.Write(make([]byte, 1000)); time.Sleep(2 * time.Second); pw.Close() }()
	r := do(t, s, testKey, "POST", "/s3cret/cfprobe/up?n=5000&stall=300&id=u2", pr)
	var rep Report
	_ = json.NewDecoder(r.Body).Decode(&rep)
	r.Body.Close()
	if rep.Received != 1000 || rep.End != "idle" {
		t.Fatalf("report %+v", rep)
	}
}

func TestLimits(t *testing.T) {
	s, _ := start(t, func(c *Config) { c.MaxBytes = 1000; c.ReqPerSec = 2 })
	r := do(t, s, testKey, "GET", "/s3cret/cfprobe/down?n=999999", nil)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if len(b) != 1000 {
		t.Errorf("n is capped at max bytes: got %d", len(b))
	}
	limited := 0
	for i := 0; i < 20; i++ {
		r := do(t, s, testKey, "GET", "/s3cret/cfprobe/ping", nil)
		r.Body.Close()
		if r.StatusCode == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Error("request rate limit never applied")
	}
}

func TestBytesPerMinuteCap(t *testing.T) {
	s, _ := start(t, func(c *Config) { c.BytesPerMin = 5000 })
	got429 := false
	for i := 0; i < 6; i++ {
		r := do(t, s, testKey, "GET", "/s3cret/cfprobe/down?n=3000", nil)
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode == 429 {
			got429 = true
		}
		time.Sleep(60 * time.Millisecond)
	}
	if !got429 {
		t.Error("per-minute byte cap never applied")
	}
}

func TestFailHook(t *testing.T) {
	var fails int
	s, _ := start(t, func(c *Config) { c.Fail = func(string) { fails++ } })
	r := do(t, s, nil, "GET", "/s3cret/cfprobe/ping", nil)
	r.Body.Close()
	if fails != 1 {
		t.Errorf("fail hook calls: %d", fails)
	}
}
