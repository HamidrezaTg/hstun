//go:build linux

package mobile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/fdbased"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	"hstun/internal/auth"
	"hstun/internal/config"
	"hstun/internal/pair"
	"hstun/internal/server"
	"hstun/internal/testutil"
)

// exitFor starts an exit with a SOCKS exit (private targets allowed, since
// the test targets live on 127.0.0.1) and returns a pair code for it.
func exitFor(t *testing.T) string { return exitWith(t, false) }

// exitWith starts the exit; with users it also has per-user keys and the code is a user's.
func exitWith(t *testing.T, users bool) string { return exitUDP(t, users, "") }

// exitUDP is exitWith with a [socks_exit] udp mode ("" = the default, dns).
func exitUDP(t *testing.T, users bool, udp string) string {
	code, _ := exitUDPStop(t, users, udp)
	return code
}

// exitUDPStop is exitUDP that also returns the function that kills the exit at once (its streams are cut after 100 ms).
func exitUDPStop(t *testing.T, users bool, udp string) (string, func()) {
	t.Helper()
	certPath, keyPath := testutil.Cert(t)
	secret := filepath.Join(t.TempDir(), "secret")
	k, _ := auth.Generate()
	if err := auth.WriteKeyFile(secret, k); err != nil {
		t.Fatal(err)
	}
	cfg := &config.ServerFile{
		Server: config.ServerSection{
			Role: config.RoleExit, Listen: "127.0.0.1:0", TLSCert: certPath, TLSKey: keyPath,
			Carriers: []string{"ws", "http"}, WSPath: "/m1/ws", HTTPPath: "/m1/h", SecretFiles: []string{secret},
			MaxConns: 256, MaxSessionsPerKey: 16, MaxStreamsPerSession: 256, AuthFailPerMinPerIP: 50, IdleTimeout: "30s", DrainTimeout: "100ms",
		},
		SocksExit: config.SocksExit{Enabled: true, DenyPrivate: false, UDP: udp},
	}
	var master []byte
	if users {
		master, _ = auth.Generate()
		mp := filepath.Join(t.TempDir(), "master")
		if err := auth.WriteKeyFile(mp, master); err != nil {
			t.Fatal(err)
		}
		cfg.Server.UserMasterFiles = []string{mp}
	}
	srv, err := server.New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = srv.Serve(ctx) }()
	stop := func() { cancel(); wg.Wait() }
	t.Cleanup(stop)
	raw, _ := os.ReadFile(certPath)
	blk, _ := pem.Decode(raw)
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	code := &pair.Code{Server: srv.Addr().String(), Carrier: "ws", WSPath: "/m1/ws", HTTPPath: "/m1/h", TLS: "spki", SPKI: hex.EncodeToString(sum[:]), Secret: hex.EncodeToString(k)}
	if users {
		tok, _ := auth.NewUserToken(time.Now().Add(time.Hour), 0)
		code.Secret, code.User = hex.EncodeToString(auth.UserKey(master, tok)), tok.Hex()
	}
	return code.String(), stop
}

func profileJSON(t *testing.T, m map[string]any) string {
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func freePort(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func waitStats(t *testing.T, f func(map[string]any) bool) map[string]any {
	t.Helper()
	var m map[string]any
	for i := 0; i < 100; i++ {
		_ = json.Unmarshal([]byte(Stats()), &m)
		if f(m) {
			return m
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("stats never matched: %v", m)
	return nil
}

func socks(addr, target string) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	host, port, _ := net.SplitHostPort(target)
	var p int
	fmt.Sscanf(port, "%d", &p)
	_, _ = c.Write([]byte{5, 1, 0})
	var r [2]byte
	if _, err := io.ReadFull(c, r[:]); err != nil {
		return nil, err
	}
	req := append([]byte{5, 1, 0, 1}, net.ParseIP(host).To4()...)
	_, _ = c.Write(append(req, byte(p>>8), byte(p)))
	var rep [10]byte
	if _, err := io.ReadFull(c, rep[:]); err != nil || rep[1] != 0 {
		return nil, fmt.Errorf("socks reply %d %v", rep[1], err)
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

func TestProxyModeCarriesTrafficToAnyTarget(t *testing.T) {
	code := exitFor(t)
	echo := testutil.Echo(t)
	proxy := freePort(t)
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": proxy}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	c, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want := bytes.Repeat([]byte("mobile "), 100000)
	go func() { _, _ = c.Write(want) }()
	got := make([]byte, len(want))
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("echo through the proxy mode: %v", err)
	}
	m := waitStats(t, func(m map[string]any) bool { s, _ := m["streams"].(float64); return s >= 1 })
	if m["carrier"] != "ws" || m["running"] != true {
		t.Fatalf("stats: %v", m)
	}
	Stop()
	if Running() {
		t.Fatal("still running after Stop")
	}
}

type countingProtector struct {
	n  atomic.Int64
	ok bool
}

func (p *countingProtector) Protect(int) bool { p.n.Add(1); return p.ok }

// dnsServer answers every DNS-over-TCP query with "ans:" + the query.
func dnsServer(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var h [2]byte
				if _, err := io.ReadFull(c, h[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(h[:]))
				_, _ = io.ReadFull(c, q)
				a := append([]byte("ans:"), q...)
				_, _ = c.Write(append([]byte{byte(len(a) >> 8), byte(len(a))}, a...))
			}()
		}
	}()
	return l.Addr().String()
}

func device(t *testing.T, fd int) *stack.Stack {
	ep, err := fdbased.New(&fdbased.Options{FDs: []int{fd}, MTU: 1500})
	if err != nil {
		t.Fatal(err)
	}
	s := stack.New(stack.Options{NetworkProtocols: []stack.NetworkProtocolFactory{ipv4.NewProtocol}, TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol}})
	if e := s.CreateNIC(1, ep); e != nil {
		t.Fatal(e)
	}
	if e := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4([4]byte{10, 0, 0, 2}).WithPrefix()}, stack.AddressProperties{}); e != nil {
		t.Fatal(e)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	t.Cleanup(s.Close)
	return s
}

func TestVPNModeAnswersDNSThroughTheTunnelAndProtectsSockets(t *testing.T) {
	code := exitFor(t)
	dns := dnsServer(t)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	prot := &countingProtector{ok: true}
	if err := Start(profileJSON(t, map[string]any{"code": code, "dns": dns}), fds[0], prot); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	if prot.n.Load() == 0 {
		t.Fatal("the tunnel's sockets were not protected")
	}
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
		t.Fatalf("dns through the tunnel: %q %v", buf[:n], err)
	}
	m := waitStats(t, func(m map[string]any) bool { s, _ := m["dns_queries"].(float64); return s >= 1 })
	if s, _ := m["streams"].(float64); s < 1 {
		t.Fatalf("the DNS query did not use a tunnel stream: %v", m)
	}
}

func TestAFailingProtectorKeepsTheTunnelDown(t *testing.T) {
	code := exitFor(t)
	prot := &countingProtector{ok: false}
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": freePort(t)}), -1, prot); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	time.Sleep(1500 * time.Millisecond)
	var m map[string]any
	_ = json.Unmarshal([]byte(Stats()), &m)
	if s, _ := m["sessions"].(float64); s != 0 || prot.n.Load() == 0 {
		t.Fatalf("a socket that could not be protected was used: %v (protect calls %d)", m, prot.n.Load())
	}
}

func TestProfilesAndCodes(t *testing.T) {
	code := exitFor(t)
	info, err := ParsePair(code)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(info, "secret\":\"") || !strings.Contains(info, `"has_secret":true`) {
		t.Fatalf("ParsePair output: %s", info)
	}
	c, _ := pair.Parse(code)
	if err := Start(profileJSON(t, map[string]any{"code": c.Join(), "proxy_listen": freePort(t)}), -1, nil); err == nil || !strings.Contains(err.Error(), "no secret") {
		t.Fatalf("a join code without a secret was accepted: %v", err)
	}
	if err := Start(profileJSON(t, map[string]any{"code": code}), -1, nil); err == nil {
		t.Fatal("a profile with neither a TUN nor a proxy was accepted")
	}
	if err := Start(`{"code": "vless://x"}`, -1, nil); err == nil {
		t.Fatal("a foreign link was accepted")
	}
	res := Probe(profileJSON(t, map[string]any{"code": code}), "ws", nil)
	if !strings.Contains(res, `"connected":true`) {
		t.Fatalf("probe: %s", res)
	}
}

func TestAUserCodeConnects(t *testing.T) {
	code := exitWith(t, true)
	echo := testutil.Echo(t)
	proxy := freePort(t)
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": proxy}), -1, nil); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	c, err := socks(proxy, echo)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

// udpServer answers every datagram with "ans:" + it.
func udpServer(t *testing.T) string {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteToUDP(append([]byte("ans:"), buf[:n]...), from)
		}
	}()
	return c.LocalAddr().String()
}

// With an exit that carries UDP, DNS goes as UDP (no TCP stream); QUIC stays
// refused by default.
func TestVPNModeCarriesUDPWhenTheExitDoes(t *testing.T) {
	code := exitUDP(t, false, "on")
	dns := udpServer(t)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(profileJSON(t, map[string]any{"code": code, "dns": dns}), fds[0], &countingProtector{ok: true}); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { l, _ := m["udp_level"].(float64); return l == 2 })
	dev := device(t, fds[1])
	ask := func(ip [4]byte, port uint16, q string) (string, error) {
		u, err := gonet.DialUDP(dev, nil, &tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4(ip), Port: port}, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		_, _ = u.Write([]byte(q))
		_ = u.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 512)
		n, err := u.Read(buf)
		return string(buf[:n]), err
	}
	q := "0123456789abQUERY"
	if ans, err := ask([4]byte{1, 1, 1, 1}, 53, q); err != nil || ans != "ans:"+q {
		t.Fatalf("dns as udp: %q %v", ans, err)
	}
	// (other UDP flows go to their own destination, which a test cannot reach
	// from the device side without a route; internal/tun and internal/e2e cover them)
	if _, err := ask([4]byte{198, 51, 100, 1}, 443, "quic"); err == nil {
		t.Fatal("QUIC was carried with the default quic = block")
	}
	m := waitStats(t, func(m map[string]any) bool { d, _ := m["dns_udp"].(float64); return d >= 1 })
	if s, _ := m["streams"].(float64); s != 0 {
		t.Fatalf("DNS used a TCP stream: %v", m)
	}
	if b, _ := m["quic_blocked"].(float64); b != 1 {
		t.Fatalf("stats %v", m)
	}
	if a, _ := m["udp_assocs"].(float64); a < 1 {
		t.Fatalf("stats %v", m)
	}
}

// An exit that carries no UDP (udp off, as an older exit): DNS falls back to TCP.
func TestVPNModeFallsBackToDNSOverTCP(t *testing.T) {
	code := exitUDP(t, false, "off")
	dns := dnsServer(t)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(profileJSON(t, map[string]any{"code": code, "dns": dns, "udp": "auto"}), fds[0], &countingProtector{ok: true}); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	waitStats(t, func(m map[string]any) bool { s, _ := m["sessions"].(float64); return s >= 1 })
	time.Sleep(300 * time.Millisecond) // the capability stream has arrived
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
		t.Fatalf("dns over tcp: %q %v", buf[:n], err)
	}
	m := waitStats(t, func(m map[string]any) bool { s, _ := m["streams"].(float64); return s >= 1 })
	if d, _ := m["dns_udp"].(float64); d != 0 || m["udp_level"].(float64) != 0 {
		t.Fatalf("stats %v", m)
	}
}

func TestProfileUDPOptions(t *testing.T) {
	code := exitFor(t)
	for _, bad := range []map[string]any{{"udp": "maybe"}, {"quic": "yes"}} {
		bad["code"], bad["proxy_listen"] = code, freePort(t)
		if err := Start(profileJSON(t, bad), -1, nil); err == nil {
			Stop()
			t.Fatalf("%v accepted", bad)
		}
	}
	if err := Start(profileJSON(t, map[string]any{"code": code, "proxy_listen": freePort(t), "udp": "off", "quic": "allow"}), -1, nil); err != nil {
		t.Fatal(err)
	}
	Stop()
}

func TestCodeConnectAndScanEdges(t *testing.T) {
	code := exitFor(t)
	c, _ := pair.Parse(code)
	host, port, _ := net.SplitHostPort(c.Server)
	c.Server = "edge.test:" + port // a name that does not resolve: only the code's connect list can reach the exit
	c.Connect = net.JoinHostPort(host, port)
	cfg, _, err := buildConfig(profileJSON(t, map[string]any{"code": c.String()}))
	if err != nil || len(cfg.Client.Connect) != 1 || cfg.Client.Connect[0] != c.Connect {
		t.Fatalf("the code's connect list was not used: %v %v", err, cfg)
	}
	cfg, _, _ = buildConfig(profileJSON(t, map[string]any{"code": c.String(), "connect": "10.9.9.9:443"}))
	if cfg.Client.Connect[0] != "10.9.9.9:443" {
		t.Fatal("the profile's connect list must win over the code's")
	}
	var r struct {
		Results []struct {
			Addr string `json:"addr"`
			OK   int    `json:"ok"`
		} `json:"results"`
		Suggest string `json:"suggest"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(ScanEdges(profileJSON(t, map[string]any{"code": c.String()}), c.Connect+",127.0.0.1:1", nil)), &r); err != nil || r.Error != "" {
		t.Fatalf("scan: %v %s", err, r.Error)
	}
	if len(r.Results) != 2 || r.Results[0].Addr != c.Connect || r.Results[0].OK != 3 || r.Results[1].OK != 0 || r.Suggest != c.Connect {
		t.Fatalf("scan results: %+v", r)
	}
	info, _ := ParsePair(c.String())
	if !strings.Contains(info, `"connect":"`+c.Connect+`"`) {
		t.Fatalf("ParsePair does not show the connect list: %s", info)
	}
}

// ECH reaches the core's config from the code and from the profile; the profile wins, and "off" turns a code's ECH off.
func TestProfileECH(t *testing.T) {
	code := exitFor(t)
	c, _ := pair.Parse(code)
	build := func(codeECH, profileECH string) string {
		c.ECH = codeECH
		m := map[string]any{"code": c.String()}
		if profileECH != "" {
			m["ech"] = profileECH
		}
		cfg, _, err := buildConfig(profileJSON(t, m))
		if err != nil {
			t.Fatalf("code ech %q, profile ech %q: %v", codeECH, profileECH, err)
		}
		return cfg.Client.TLSECH
	}
	if got := build("", ""); got != "" {
		t.Errorf("no ECH asked for, got %q", got)
	}
	if got := build("cloudflare", ""); got != "cloudflare" {
		t.Errorf("the code's ech was not used: %q", got)
	}
	if got := build("", "cloudflare"); got != "cloudflare" {
		t.Errorf("the profile's ech was not used: %q", got)
	}
	if got := build("cloudflare", "off"); got != "" {
		t.Errorf("the profile's off must turn the code's ECH off: %q", got)
	}
	c.ECH = ""
	if _, _, err := buildConfig(profileJSON(t, map[string]any{"code": c.String(), "ech": "not a key!"})); err == nil {
		t.Error("a bad ech value was accepted")
	}
}
