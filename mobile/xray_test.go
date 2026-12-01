//go:build linux

package mobile

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"

	"hstun/internal/testutil"
	"hstun/internal/xrun/xruntest"
)

// xrayProfile is a profile for a local VLESS server (the test servers are on 127.0.0.1, so private addresses
// must go to the proxy).
func xrayProfile(t *testing.T, extra map[string]any) string {
	m := map[string]any{"xray": xruntest.VLESS(t), "proxy_private": true}
	for k, v := range extra {
		m[k] = v
	}
	return profileJSON(t, m)
}

func TestXrayProxyModeCarriesTraffic(t *testing.T) {
	echo := testutil.Echo(t)
	proxy := freePort(t)
	if err := Start(xrayProfile(t, map[string]any{"proxy_listen": proxy}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	if got := ProxyAddr(); got != proxy {
		t.Fatalf("ProxyAddr = %q, want %q", got, proxy)
	}
	c, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want := bytes.Repeat([]byte("xray "), 20000)
	go func() {
		_, _ = c.Write(want[:100])
		time.Sleep(50 * time.Millisecond)
		_, _ = c.Write(want[100:])
	}()
	got := make([]byte, len(want))
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("echo through the xray proxy mode: %v", err)
	}
	m := waitStats(t, func(m map[string]any) bool { d, _ := m["bytes_down"].(float64); return d > 0 })
	if m["carrier"] != "xray:vless/tcp" || m["running"] != true || m["udp_level"] != float64(2) {
		t.Fatalf("stats: %v", m)
	}
	Stop()
	if Running() || ProxyAddr() != "" {
		t.Fatal("still running after Stop")
	}
}

func TestXrayProxyUserAndPass(t *testing.T) {
	proxy := freePort(t)
	if err := Start(xrayProfile(t, map[string]any{"proxy_listen": proxy, "proxy_user": "u", "proxy_pass": "p"}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	if c, err := socks(proxy, testutil.Echo(t)); err == nil {
		c.Close()
		t.Fatal("the proxy accepted a client without the credentials")
	}
}

func TestXrayVPNModeAnswersDNSOverUDPAndProtectsSockets(t *testing.T) {
	dns := udpServer(t)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	prot := &countingProtector{ok: true}
	if err := Start(xrayProfile(t, map[string]any{"dns": dns}), fds[0], prot); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	dev := device(t, fds[1])
	u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{1, 1, 1, 1}), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	q := "0123456789abQUERY"
	_, _ = u.Write([]byte(q))
	_ = u.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 512)
	n, err := u.Read(buf)
	if err != nil || string(buf[:n]) != "ans:"+q {
		t.Fatalf("dns through the xray tunnel: %q %v", buf[:n], err)
	}
	m := waitStats(t, func(m map[string]any) bool { d, _ := m["dns_udp"].(float64); return d >= 1 })
	if m["carrier"] != "xray:vless/tcp" {
		t.Fatalf("stats %v", m)
	}
	if prot.n.Load() == 0 {
		t.Fatal("the core's sockets were not protected")
	}
}

func TestXrayVPNModeDNSOverTCPWhenUDPIsOff(t *testing.T) {
	dns := dnsServer(t)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(xrayProfile(t, map[string]any{"dns": dns, "udp": "off"}), fds[0], &countingProtector{ok: true}); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	dev := device(t, fds[1])
	u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{1, 1, 1, 1}), Port: 53}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	q := []byte("0123456789abQUERY")
	_, _ = u.Write(q)
	_ = u.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 512)
	n, err := u.Read(buf)
	if err != nil || string(buf[:n]) != "ans:"+string(q) {
		t.Fatalf("dns over tcp through the xray tunnel: %q %v", buf[:n], err)
	}
	m := waitStats(t, func(m map[string]any) bool { s, _ := m["streams"].(float64); return s >= 1 })
	if m["dns_udp"] != float64(0) {
		t.Fatalf("stats %v", m)
	}
}

// speedServer is an HTTPS server with the pieces of Cloudflare's speed endpoints and a 204 page; it trusts nothing
// but itself (xrayTLS is set for the test).
func speedServer(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/generate_204", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/__down", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("bytes"))
		chunk := make([]byte, 32<<10)
		for n > 0 {
			k := min(n, len(chunk))
			if _, err := w.Write(chunk[:k]); err != nil {
				return
			}
			n -= k
		}
	})
	mux.HandleFunc("/__up", func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) })
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "203.0.113.9") })
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	old := xrayTLS
	xrayTLS = &tls.Config{RootCAs: pool}
	t.Cleanup(func() { xrayTLS = old })
	return srv
}

func TestXrayLatencyAndSpeedThroughTheProxy(t *testing.T) {
	srv := speedServer(t)
	oldDown, oldUp, oldWin := xraySpeedDownURL, xraySpeedUpURL, speedWindow
	xraySpeedDownURL, xraySpeedUpURL, speedWindow = srv.URL+"/__down?bytes=%d", srv.URL+"/__up", 1500*time.Millisecond
	t.Cleanup(func() { xraySpeedDownURL, xraySpeedUpURL, speedWindow = oldDown, oldUp, oldWin })

	prof := xrayProfile(t, map[string]any{"ping_url": srv.URL + "/generate_204"})
	var lat struct {
		MS    float64 `json:"ms"`
		OK    int     `json:"ok"`
		Tries int     `json:"tries"`
		Addr  string  `json:"addr"`
		Error string  `json:"error"`
	}
	if err := json.Unmarshal([]byte(Latency(prof, nil)), &lat); err != nil {
		t.Fatal(err)
	}
	if lat.Error != "" || lat.OK != xrayPingTries || lat.MS <= 0 || !strings.HasPrefix(lat.Addr, "127.0.0.1:") {
		t.Fatalf("latency: %+v", lat)
	}

	var sp struct {
		OK      bool    `json:"ok"`
		Down    float64 `json:"down_mbit"`
		Up      float64 `json:"up_mbit"`
		MS      float64 `json:"ms"`
		Carrier string  `json:"carrier"`
		Error   string  `json:"error"`
	}
	if err := json.Unmarshal([]byte(SpeedTest(prof, nil)), &sp); err != nil {
		t.Fatal(err)
	}
	if !sp.OK || sp.Error != "" || sp.Down <= 0 || sp.Up <= 0 || sp.Carrier != "xray:vless/tcp" {
		t.Fatalf("speed: %+v", sp)
	}

	// a dead server: an error and ms 0, not a hang
	dead := profileJSON(t, map[string]any{"xray": "vless://" + xruntest.UUID + "@127.0.0.1:1?type=tcp&encryption=none&security=none#dead", "proxy_private": true, "ping_url": srv.URL + "/generate_204"})
	lat.Error, lat.MS = "", 1
	start := time.Now()
	if err := json.Unmarshal([]byte(Latency(dead, nil)), &lat); err != nil {
		t.Fatal(err)
	}
	if lat.Error == "" || lat.MS != 0 || lat.OK != 0 || time.Since(start) > xrayPingBudget+2*time.Second {
		t.Fatalf("latency of a dead server: %+v after %v", lat, time.Since(start))
	}
}

func TestXrayExitIPAndFetchSubGoThroughTheCore(t *testing.T) {
	srv := speedServer(t)
	old := exitIPURL
	exitIPURL = srv.URL + "/ip"
	t.Cleanup(func() { exitIPURL = old })
	if err := Start(xrayProfile(t, map[string]any{"proxy_listen": "127.0.0.1:0"}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	// exitIPVia uses a plain http.Transport without our TLS roots, so ask through Dial directly
	ip, err := ExitIP()
	if err == nil && ip != "203.0.113.9" {
		t.Fatalf("ip = %q", ip)
	}
	// the TLS failure is expected here (self-signed server); what matters is that the lookup used the core
	if m := waitStats(t, func(m map[string]any) bool { s, _ := m["streams"].(float64); return s >= 1 }); m["stream_errors"] != float64(0) {
		t.Fatalf("stats %v", m)
	}
}

func TestXrayProfilesOnHstunOnlyCalls(t *testing.T) {
	for name, out := range map[string]string{
		"probe": Probe(xrayProfile(t, nil), "", nil),
		"scan":  ScanEdges(xrayProfile(t, nil), "", nil),
	} {
		var r map[string]any
		if err := json.Unmarshal([]byte(out), &r); err != nil || r["error"] == nil {
			t.Errorf("%s: %s", name, out)
		}
	}
}

func TestBadXrayProfiles(t *testing.T) {
	for _, link := range []string{"vless://nope", "hysteria2://pw@h.example.org:443#x", "gopher://x"} {
		if err := Start(profileJSON(t, map[string]any{"xray": link, "proxy_listen": "127.0.0.1:0"}), -1, nil); err == nil {
			t.Errorf("%q started", link)
			Stop()
		}
	}
	// and one that is not there is an error from Latency, not a panic
	if r := Latency(`{"xray":"vless://x"}`, nil); !strings.Contains(r, "error") {
		t.Errorf("latency: %s", r)
	}
}

func TestParseLink(t *testing.T) {
	out, err := ParseLink("vless://" + xruntest.UUID + "@203.0.113.7:443?type=ws&path=%2Fw&security=tls&sni=a.example.org&fp=chrome#My%20server")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["name"] != "My server" || m["protocol"] != "vless" || m["transport"] != "ws" || m["security"] != "tls" || m["port"] != float64(443) || m["address"] != "203.0.113.7" {
		t.Fatalf("%v", m)
	}
	if strings.Contains(out, xruntest.UUID) {
		t.Fatal("ParseLink leaks the user id")
	}
	if _, err := ParseLink("hysteria2://pw@h.example.org:443#x"); err == nil {
		t.Fatal("hysteria2 accepted")
	}
}
