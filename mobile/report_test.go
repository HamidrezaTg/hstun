package mobile

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReportSendPostsJSONAndHidesTheURL(t *testing.T) {
	var got string
	var ctype, ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, ctype, ua = string(b), r.Header.Get("Content-Type"), r.Header.Get("User-Agent")
		if r.URL.Path == "/sub/secret-token/report" {
			w.WriteHeader(204)
			return
		}
		http.Error(w, "no", 403)
	}))
	defer srv.Close()
	var r struct {
		Status int
		Error  string
	}
	if err := json.Unmarshal([]byte(ReportSend(srv.URL+"/sub/secret-token/report", `{"v":1}`)), &r); err != nil || r.Status != 204 {
		t.Fatalf("%v %+v", err, r)
	}
	if got != `{"v":1}` || ctype != "application/json" || !strings.HasPrefix(ua, "PTunnel/") {
		t.Fatalf("%q %q %q", got, ctype, ua)
	}
	r.Error = ""
	_ = json.Unmarshal([]byte(ReportSend(srv.URL+"/sub/secret-token/nope", `{}`)), &r)
	if !strings.Contains(r.Error, "403") || strings.Contains(r.Error, "secret-token") {
		t.Fatalf("error %q", r.Error)
	}
	_ = json.Unmarshal([]byte(ReportSend("http://127.0.0.1:1/secret-token/report", `{}`)), &r)
	if r.Error == "" || strings.Contains(r.Error, "secret-token") {
		t.Fatalf("a refused connection must be an error without the URL: %q", r.Error)
	}
	// larger than the cap and a bad scheme are refused before any request
	var hits atomic.Int32
	big := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer big.Close()
	for _, c := range []struct{ url, body string }{{big.URL, strings.Repeat("x", MaxReport+1)}, {"ftp://x/y", "{}"}} {
		r.Error = ""
		_ = json.Unmarshal([]byte(ReportSend(c.url, c.body)), &r)
		if r.Error == "" {
			t.Fatalf("accepted %.20s", c.url)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("a request was made")
	}
}

func TestASNLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok/asn":
			_, _ = io.WriteString(w, `{"asn":44244,"org":"Iran Cell Service","cc":"ir","extra":"ignored"}`)
		case "/bad/asn":
			_, _ = io.WriteString(w, `{"asn":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var a struct {
		ASN     int64
		Org, CC string
		Error   string
	}
	if err := json.Unmarshal([]byte(ASNLookup(srv.URL+"/ok/asn", nil)), &a); err != nil || a.ASN != 44244 || a.Org != "Iran Cell Service" || a.CC != "IR" {
		t.Fatalf("%v %+v", err, a)
	}
	for _, p := range []string{"/bad/asn", "/missing/asn"} {
		a.Error = ""
		_ = json.Unmarshal([]byte(ASNLookup(srv.URL+p, nil)), &a)
		if a.Error == "" {
			t.Fatalf("%s accepted", p)
		}
	}
}
