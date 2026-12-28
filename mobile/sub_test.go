package mobile

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"hstun/internal/pair"
)

func testPairCode(t *testing.T) string {
	t.Helper()
	c := &pair.Code{Server: "ex.example.org:443", Carrier: "chunk", TLS: "system", Secret: strings.Repeat("ab", 32)}
	return c.String()
}

func TestParsePairAcceptsShareLine(t *testing.T) {
	line := "hstun://" + strings.TrimPrefix(testPairCode(t), "hstun-pair:") + "#My%20exit"
	js, err := ParsePair(line)
	if err != nil || !strings.Contains(js, `"name":"My exit"`) || !strings.Contains(js, `"has_secret":true`) || strings.Contains(js, "abab") {
		t.Fatalf("%v %s", err, js)
	}
	if _, _, err := buildConfig(`{"code":"` + line + `"}`); err != nil {
		t.Fatal(err)
	}
}

func TestFetchSubDirectAndThroughTunnel(t *testing.T) {
	code := "hstun://" + strings.TrimPrefix(testPairCode(t), "hstun-pair:") + "#Paris"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "PTunnel/") {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Profile-Title", "Test")
		w.Header().Set("Profile-Update-Interval", "6")
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=4")
		if r.URL.Path == "/foreign" {
			fmt.Fprint(w, code+"\nvless://u@h.example.com:443#X\n")
			return
		}
		fmt.Fprint(w, code+"\nbogus\n")
	}))
	defer srv.Close()

	check := func(js string) {
		t.Helper()
		var r struct {
			Entries   []map[string]string `json:"entries"`
			Skipped   int                 `json:"skipped"`
			Title     string              `json:"title"`
			IntervalS int                 `json:"interval_s"`
			Userinfo  map[string]int64    `json:"userinfo"`
		}
		if err := json.Unmarshal([]byte(js), &r); err != nil {
			t.Fatal(err, js)
		}
		if len(r.Entries) != 1 || r.Skipped != 1 || r.Title != "Test" || r.IntervalS != 21600 || r.Userinfo["total"] != 3 || r.Userinfo["expire"] != 4 {
			t.Fatalf("%s", js)
		}
		if r.Entries[0]["kind"] != "hstun" || r.Entries[0]["name"] != "Paris" || len(r.Entries[0]["group"]) != 16 || r.Entries[0]["raw"] != code {
			t.Fatalf("%s", js)
		}
	}
	js, err := fetchSubVia(context.Background(), nil, srv.URL+"/sub")
	if err != nil {
		t.Fatal(err)
	}
	check(js)

	var used atomic.Int32
	dial := func(ctx context.Context, addr string) (net.Conn, error) {
		used.Add(1)
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	js, err = fetchSubVia(context.Background(), dial, srv.URL+"/sub")
	if err != nil {
		t.Fatal(err)
	}
	check(js)
	if used.Load() == 0 {
		t.Fatal("the tunnel dialer was not used")
	}
	// a subscription with a foreign link is refused as a whole, with the count and no entries
	js, err = fetchSubVia(context.Background(), nil, srv.URL+"/foreign")
	if err != nil {
		t.Fatal(err)
	}
	var fr struct {
		Error   string           `json:"error"`
		Foreign int              `json:"foreign"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(js), &fr); err != nil || fr.Foreign != 1 || fr.Error == "" || len(fr.Entries) != 0 {
		t.Fatalf("foreign: %v %s", err, js)
	}
	if _, err := fetchSubVia(context.Background(), nil, "ftp://x/y"); err == nil {
		t.Fatal("ftp accepted")
	}
	// FetchSub with no tunnel running goes direct
	if Running() {
		t.Skip("a tunnel is running")
	}
	if js, err := FetchSub(srv.URL + "/sub"); err != nil {
		t.Fatal(err)
	} else {
		check(js)
	}
}

func TestFetchSubReturnsMirrors(t *testing.T) {
	code := "hstun://" + strings.TrimPrefix(testPairCode(t), "hstun-pair:") + "#Paris"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("PTunnel-Mirrors", "https://m1.example.org/p/t, https://m2.example.org/p/t, http://plain.example.org/x")
		fmt.Fprint(w, code+"\n")
	}))
	defer srv.Close()
	js, err := fetchSubVia(context.Background(), nil, srv.URL+"/sub")
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Mirrors []string `json:"mirrors"`
	}
	if err := json.Unmarshal([]byte(js), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Mirrors) != 2 || r.Mirrors[0] != "https://m1.example.org/p/t" {
		t.Fatalf("mirrors %v (only absolute https URLs are kept) in %s", r.Mirrors, js)
	}
}
