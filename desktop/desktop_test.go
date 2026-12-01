package desktop

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hstun/desktop/localexit"
	"hstun/internal/xrun/xruntest"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func origin(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "origin-ok") })}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String()
}

func waitSessions(t *testing.T) {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var s map[string]any
		_ = json.Unmarshal([]byte(Stats()), &s)
		if n, _ := s["sessions"].(float64); n > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no session: %s", Stats())
}

func TestProxyModeWithHTTPProxy(t *testing.T) {
	code, stop, err := localexit.Start(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	socks, httpAddr, org := freeAddr(t), freeAddr(t), origin(t)
	prof, _ := json.Marshal(map[string]any{"code": code, "proxy_listen": socks, "http_listen": httpAddr})
	if e := Start(string(prof)); e != "" {
		t.Fatal(e)
	}
	defer Stop()
	if !Running() {
		t.Fatal("not running")
	}
	waitSessions(t)

	// through SOCKS5
	c, err := dialSOCKS(socks, org)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	c.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("socks: %q", b)
	}

	// through the HTTP proxy: a plain request and a CONNECT
	pu, _ := url.Parse("http://" + httpAddr)
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 10 * time.Second}
	r, err := hc.Get("http://" + org + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("http proxy: %q", b)
	}
	pc, err := net.Dial("tcp", httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_, _ = io.WriteString(pc, "CONNECT "+org+" HTTP/1.1\r\nHost: "+org+"\r\n\r\n")
	br := bufio.NewReader(pc)
	cr, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || cr.StatusCode != 200 {
		t.Fatalf("connect: %v %v", err, cr)
	}
	_, _ = io.WriteString(pc, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	resp, err = http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	if string(b) != "origin-ok" {
		t.Fatalf("connect tunnel: %q", b)
	}

	var lines []string
	if err := json.Unmarshal([]byte(LogPoll()), &lines); err != nil || len(lines) == 0 {
		t.Fatalf("log: %v %v", err, lines)
	}
	Stop()
	if Running() {
		t.Fatal("still running after Stop")
	}
	if _, err := net.Dial("tcp", httpAddr); err == nil {
		t.Fatal("http proxy still listening after Stop")
	}
}

func TestFetchSubJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "vless://u@h.example.com:443#X\n")
	}))
	defer srv.Close()
	var ok struct {
		Entries []map[string]string `json:"entries"`
	}
	if err := json.Unmarshal([]byte(FetchSub(srv.URL+"/ok")), &ok); err != nil || len(ok.Entries) != 1 || ok.Entries[0]["name"] != "X" {
		t.Fatalf("ok: %v %+v", err, ok)
	}
	var bad map[string]any
	if err := json.Unmarshal([]byte(FetchSub(srv.URL+"/missing")), &bad); err != nil || bad["error"] == nil {
		t.Fatalf("404: %v %v", err, bad)
	}
	if err := json.Unmarshal([]byte(FetchSub("ftp://x/y")), &bad); err != nil || bad["error"] == nil {
		t.Fatalf("ftp: %v %v", err, bad)
	}
}

func TestErrorsAreJSON(t *testing.T) {
	var m map[string]string
	if err := json.Unmarshal([]byte(ParsePair("nonsense")), &m); err != nil || m["error"] == "" {
		t.Fatalf("parse pair: %v %v", err, m)
	}
	if e := Start(`{"code":"nonsense"}`); e == "" {
		t.Fatal("a bad code started")
	}
	if err := json.Unmarshal([]byte(ExitIP()), &m); err != nil || m["error"] == "" {
		t.Fatalf("exit ip: %v %v", err, m)
	}
	m = nil
	if err := json.Unmarshal([]byte(ExitInfo()), &m); err != nil || m["error"] == "" {
		t.Fatalf("exit info: %v %v", err, m)
	}
	m = nil
	if err := json.Unmarshal([]byte(Latency(`{"code":"nonsense"}`)), &m); err != nil || m["error"] == "" {
		t.Fatalf("latency: %v %v", err, m)
	}
}

type fakeStore struct {
	v         proxyValues
	refreshed int
}

func (f *fakeStore) read() (proxyValues, error) { return f.v, nil }
func (f *fakeStore) write(v proxyValues) error {
	if v.AutoDetect == nil { // as the registry store: no value = the blob is left alone
		v.AutoDetect = f.v.AutoDetect
	}
	f.v = v
	return nil
}
func (f *fakeStore) refresh() { f.refreshed++ }

func TestSysProxySetAndRestore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "PTunnel", "sysproxy-backup.json")
	old := backupPath
	backupPath = func() (string, error) { return p, nil }
	defer func() { backupPath = old }()

	zero, srv, pac, on := uint32(0), "corp:8080", "http://corp/pac", true
	st := &fakeStore{v: proxyValues{ProxyEnable: &zero, ProxyServer: &srv, AutoConfigURL: &pac, AutoDetect: &on}}
	if err := setSysProxy(st, "127.0.0.1:10809", "127.0.0.1:10808"); err != nil {
		t.Fatal(err)
	}
	if *st.v.ProxyEnable != 1 || *st.v.ProxyServer != "http=127.0.0.1:10809;https=127.0.0.1:10809;socks=127.0.0.1:10808" || st.v.AutoConfigURL != nil {
		t.Fatalf("set: %+v", st.v)
	}
	if st.v.AutoDetect == nil || *st.v.AutoDetect {
		t.Fatal("WPAD auto-detect left on while the system proxy is set (audit F3-06)")
	}
	if !sysProxyActive() {
		t.Fatal("not active after set")
	}
	// a second set (reconnect) keeps the user's original values in the backup
	if err := setSysProxy(st, "127.0.0.1:1", ""); err != nil {
		t.Fatal(err)
	}
	if err := restoreSysProxy(st); err != nil {
		t.Fatal(err)
	}
	if *st.v.ProxyEnable != 0 || *st.v.ProxyServer != srv || *st.v.AutoConfigURL != pac || st.v.ProxyOverride != nil || !*st.v.AutoDetect {
		t.Fatalf("restore: %+v", st.v)
	}
	if sysProxyActive() {
		t.Fatal("still active after restore")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("backup left behind")
	}
	// restore without a backup changes nothing (the app calls it at every start)
	before := st.refreshed
	if err := restoreSysProxy(st); err != nil || st.refreshed != before {
		t.Fatal("restore without backup did something")
	}
	if !strings.Contains(proxyOverride, "<local>") {
		t.Fatal("override lost <local>")
	}
}

func TestConnectionBlobAutoDetect(t *testing.T) {
	// version 0x46, counter 7, flags DIRECT|AUTO_DETECT, then empty strings
	b := []byte{0x46, 0, 0, 0, 7, 0, 0, 0, 9, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	if on, ok := blobAutoDetect(b); !ok || !on {
		t.Fatal("auto-detect not read")
	}
	off := setBlobAutoDetect(b, false)
	if on, _ := blobAutoDetect(off); on || off[8] != 1 || off[4] != 8 {
		t.Fatalf("clear: % x", off)
	}
	if b[8] != 9 {
		t.Fatal("the input was changed")
	}
	if back := setBlobAutoDetect(off, true); back[8] != 9 || back[4] != 9 {
		t.Fatalf("set: % x", back)
	}
	if setBlobAutoDetect(b[:10], false) != nil {
		t.Fatal("a short blob was changed")
	}
}

// Audit F3-02: the app's proxy mode on random ports with SOCKS5 credentials; the
// HTTP proxy authenticates to the SOCKS5 itself.
func TestProxyModeRandomPortsAndSocksAuth(t *testing.T) {
	code, stop, err := localexit.Start(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	org := origin(t)
	prof, _ := json.Marshal(map[string]any{"code": code, "proxy_listen": "127.0.0.1:0", "http_listen": "127.0.0.1:0",
		"proxy_user": "ptunnel", "proxy_pass": "per-session-secret"})
	if e := Start(string(prof)); e != "" {
		t.Fatal(e)
	}
	defer Stop()
	waitSessions(t)
	var info map[string]string
	if err := json.Unmarshal([]byte(ProxyInfo()), &info); err != nil || strings.HasSuffix(info["socks"], ":0") || strings.HasSuffix(info["http"], ":0") || info["socks"] == "" || info["http"] == "" {
		t.Fatalf("proxy info: %v %v", info, err)
	}
	if c, err := dialSOCKS(info["socks"], org); err == nil {
		c.Close()
		t.Fatal("the SOCKS5 let a client without credentials in")
	}
	if c, err := dialSOCKSAuth(info["socks"], org, "ptunnel", "wrong"); err == nil {
		c.Close()
		t.Fatal("the SOCKS5 let a wrong password in")
	}
	c, err := dialSOCKSAuth(info["socks"], org, "ptunnel", "per-session-secret")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	pu, _ := url.Parse("http://" + info["http"])
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 10 * time.Second}
	r, err := hc.Get("http://" + org + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("http proxy: %q", b)
	}
	Stop()
	if ProxyInfo() != "{}" {
		t.Fatalf("proxy info after Stop: %s", ProxyInfo())
	}
}

func TestSpeedTestAgainstALocalExit(t *testing.T) {
	code, stop, err := localexit.Start(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	prof, _ := json.Marshal(map[string]any{"code": code})
	var r struct {
		OK       bool    `json:"ok"`
		DownMbit float64 `json:"down_mbit"`
		UpMbit   float64 `json:"up_mbit"`
		Error    string  `json:"error"`
	}
	if err := json.Unmarshal([]byte(SpeedTest(string(prof))), &r); err != nil || !r.OK || r.DownMbit <= 0 || r.UpMbit <= 0 {
		t.Fatalf("speed test: %v %+v", err, r)
	}
	r.Error = ""
	if err := json.Unmarshal([]byte(SpeedTest(`{"code":"nonsense"}`)), &r); err != nil || r.Error == "" {
		t.Fatalf("speed test of a bad code: %v %+v", err, r)
	}
	SpeedCancel() // nothing running: harmless
}

// An xray profile (a VLESS link to a local Xray server) serves the same SOCKS5 and HTTP proxies.
func TestXrayProfileProxyModeWithHTTPProxy(t *testing.T) {
	socks, httpAddr, org := freeAddr(t), freeAddr(t), origin(t)
	prof, _ := json.Marshal(map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true, "proxy_listen": socks, "http_listen": httpAddr})
	if e := Start(string(prof)); e != "" {
		t.Fatal(e)
	}
	defer Stop()
	if !Running() {
		t.Fatal("not running")
	}
	pu, _ := url.Parse("http://" + httpAddr)
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 10 * time.Second}
	r, err := hc.Get("http://" + org + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("http proxy over xray: %q", b)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(Stats()), &s); err != nil || s["carrier"] != "xray:vless/tcp" {
		t.Fatalf("stats %s", Stats())
	}
	var l map[string]any
	if err := json.Unmarshal([]byte(ParseLink("vless://x@h.example.org:1?type=tcp")), &l); err != nil || l["protocol"] != "vless" {
		t.Fatalf("ParseLink: %v %v", l, err)
	}
	if err := json.Unmarshal([]byte(ParseLink("nope")), &l); err != nil || l["error"] == nil {
		t.Fatalf("ParseLink of junk: %v", l)
	}
}

// A pool of two Xray profiles serves the HTTP proxy, and the pool shows in the stats.
func TestPoolProfileProxyModeWithHTTPProxy(t *testing.T) {
	socks, httpAddr, org := freeAddr(t), freeAddr(t), origin(t)
	ping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(ping.Close)
	member := func(id string) map[string]any {
		return map[string]any{"id": id, "name": id, "profile": map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true, "ping_url": ping.URL}}
	}
	prof, _ := json.Marshal(map[string]any{"proxy_listen": socks, "http_listen": httpAddr,
		"pool": map[string]any{"hot": 2, "members": []any{member("a"), member("b")}}})
	if e := Start(string(prof)); e != "" {
		t.Fatal(e)
	}
	defer Stop()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var s struct {
			Pool struct {
				Hot int `json:"hot"`
			} `json:"pool"`
		}
		_ = json.Unmarshal([]byte(Stats()), &s)
		if s.Pool.Hot == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pool never got two hot members: %s", Stats())
		}
		time.Sleep(100 * time.Millisecond)
	}
	pu, _ := url.Parse("http://" + httpAddr)
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 10 * time.Second}
	r, err := hc.Get("http://" + org + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(b) != "origin-ok" {
		t.Fatalf("http proxy over the pool: %q", b)
	}
	PoolSetVisible(false)
	PoolSetVisible(true)
}
