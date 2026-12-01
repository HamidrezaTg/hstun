package xrun

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"

	"hstun/internal/xlink"
)

const uuid = "5783a3e7-e373-51cd-8642-c83782b807c5"

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startServer runs an Xray server (inbound + freedom) in this process on a free port.
func startServer(t *testing.T, inbound map[string]any) int {
	t.Helper()
	port := freePort(t)
	inbound["listen"], inbound["port"], inbound["tag"] = "127.0.0.1", port, "in"
	cfg, _ := json.Marshal(map[string]any{
		"inbounds": []any{inbound},
		// Xray 26.6+ blocks private destinations behind VLESS/VMess/Trojan/SS servers by default; the tests' targets are on 127.0.0.1
		"outbounds": []any{map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{
			"finalRules": []any{map[string]any{"action": "allow", "ip": []string{"0.0.0.0/0", "::/0"}}}}}},
	})
	pb, err := serial.LoadJSONConfig(bytes.NewReader(cfg))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := core.New(pb)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return port
}

func tcpEcho(t *testing.T) string {
	t.Helper()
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
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return l.Addr().String()
}

func udpEcho(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, a, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(buf[:n], a)
		}
	}()
	return pc.LocalAddr().String()
}

func roundTripTCP(t *testing.T, in *Instance, echo string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := in.Dial(ctx, "tcp", echo)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	msg := bytes.Repeat([]byte("hello xray "), 5000) // 55 KB: more than one read
	go func() {
		// Xray's trojan outbound fails ("buffer is full") when more than one buffer of data is waiting for
		// its first write, so the first bytes go alone and the rest after the header has been sent.
		if _, err := c.Write(msg[:16]); err != nil {
			return
		}
		time.Sleep(150 * time.Millisecond)
		c.Write(msg[16:])
	}()
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, msg) {
		t.Fatal("echo differs")
	}
}

func roundTripUDP(t *testing.T, in *Instance, echo string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := in.Dial(ctx, "udp", echo)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	for i := range 3 {
		msg := []byte(fmt.Sprintf("datagram %d", i))
		if _, err := c.Write(msg); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 100)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		if string(buf[:n]) != string(msg) {
			t.Fatalf("got %q want %q", buf[:n], msg)
		}
	}
}

func TestProtocols(t *testing.T) {
	tcpAddr, udpAddr := tcpEcho(t), udpEcho(t)
	ssKey := "YctPZ6U7xPPcU+gp3u+0tx/tRizJN9K8y+uKlW2qjlI="
	cases := []struct {
		name    string
		inbound map[string]any
		link    func(port int) string
	}{
		{"vless", map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"}},
			func(p int) string {
				return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#v", uuid, p)
			}},
		{"vmess", map[string]any{"protocol": "vmess", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}}},
			func(p int) string {
				return "vmess://" + b64(fmt.Sprintf(`{"v":"2","ps":"vm","add":"127.0.0.1","port":%d,"id":"%s","scy":"auto","net":"tcp","type":"none","tls":"none"}`, p, uuid))
			}},
		{"trojan", map[string]any{"protocol": "trojan", "settings": map[string]any{"clients": []any{map[string]any{"password": "pw-123"}}}},
			func(p int) string {
				return fmt.Sprintf("trojan://pw-123@127.0.0.1:%d?type=tcp&security=none#t", p)
			}},
		{"shadowsocks", map[string]any{"protocol": "shadowsocks", "settings": map[string]any{"method": "aes-256-gcm", "password": "pw-ss", "network": "tcp,udp"}},
			func(p int) string {
				return fmt.Sprintf("ss://%s@127.0.0.1:%d#s", b64url("aes-256-gcm:pw-ss"), p)
			}},
		{"shadowsocks-2022", map[string]any{"protocol": "shadowsocks", "settings": map[string]any{"method": "2022-blake3-aes-256-gcm", "password": ssKey, "network": "tcp,udp"}},
			func(p int) string {
				return fmt.Sprintf("ss://2022-blake3-aes-256-gcm:%s@127.0.0.1:%d#s2", strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(ssKey), p)
			}},
		{"vless-ws", map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"},
			"streamSettings": map[string]any{"network": "ws", "wsSettings": map[string]any{"path": "/w"}}},
			func(p int) string {
				return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=ws&encryption=none&path=%%2Fw&host=h.example.org&security=none#w", uuid, p)
			}},
		{"vless-grpc", map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"},
			"streamSettings": map[string]any{"network": "grpc", "grpcSettings": map[string]any{"serviceName": "svc"}}},
			func(p int) string {
				return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=grpc&serviceName=svc&mode=gun&encryption=none&security=none#g", uuid, p)
			}},
		{"vless-httpupgrade", map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"},
			"streamSettings": map[string]any{"network": "httpupgrade", "httpupgradeSettings": map[string]any{"path": "/u"}}},
			func(p int) string {
				return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=httpupgrade&path=%%2Fu&encryption=none&security=none#u", uuid, p)
			}},
		{"vless-xhttp", map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"},
			"streamSettings": map[string]any{"network": "xhttp", "xhttpSettings": map[string]any{"path": "/x"}}},
			func(p int) string {
				return fmt.Sprintf("vless://%s@127.0.0.1:%d?type=xhttp&path=%%2Fx&mode=auto&encryption=none&security=none#x", uuid, p)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			port := startServer(t, tc.inbound)
			ob, meta, err := xlink.ToOutbound(tc.link(port))
			if err != nil {
				t.Fatal(err)
			}
			if raceEnabled && tc.name == "vless-xhttp" {
				t.Skip("Xray's splithttp transport has data races of its own (upload queue, WaitReadCloser)")
			}
			logs := &logBuf{}
			in, err := Start(ob, Options{ProxyPrivate: true, Logger: slog.New(slog.NewTextHandler(logs, nil))})
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			roundTripTCP(t, in, tcpAddr)
			_ = meta
			if raceEnabled && tc.name == "shadowsocks-2022" {
				t.Log("UDP skipped under -race: Xray's shadowsocks_2022 outbound has a data race in singbridge.PacketConnWrapper")
			} else {
				roundTripUDP(t, in, udpAddr)
			}
			// (Xray's trojan outbound does not count its uplink.)
			if strings.Contains(logs.String(), "deprecated") {
				t.Errorf("deprecation chatter is not filtered: %s", logs.String())
			}
			if down, up := in.Bytes(); down == 0 || (up == 0 && tc.name != "trojan") {
				t.Errorf("Bytes() = %d, %d: the traffic did not go through the proxy outbound", down, up)
			}
		})
	}
}

// logBuf collects the core's log lines (it is written from the core's goroutines, even after a test ends).
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func TestTLSSelfSigned(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "xrun.test"}, DNSNames: []string{"xrun.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(key)
	certPEM := strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))), "\n")
	keyPEM := strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))), "\n")
	port := startServer(t, map[string]any{"protocol": "trojan", "settings": map[string]any{"clients": []any{map[string]any{"password": "pw"}}},
		"streamSettings": map[string]any{"network": "tcp", "security": "tls", "tlsSettings": map[string]any{
			"serverName": "xrun.test", "certificates": []any{map[string]any{"certificate": certPEM, "key": keyPEM}}}}})
	echo := tcpEcho(t)

	// a client that trusts nothing must fail ...
	ob, _, err := xlink.ToOutbound(fmt.Sprintf("trojan://pw@127.0.0.1:%d?type=tcp&security=tls&sni=xrun.test#t", port))
	if err != nil {
		t.Fatal(err)
	}
	in, err := Start(ob, Options{ProxyPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, err := in.Dial(ctx, "tcp", echo); err == nil {
		// Dial returns before the first byte; the failure shows on use.
		c.SetDeadline(time.Now().Add(3 * time.Second))
		c.Write([]byte("x"))
		if n, err := c.Read(make([]byte, 1)); err == nil || n != 0 {
			t.Fatal("an untrusted certificate was accepted")
		}
		c.Close()
	}
	in.Close()

	// ... and one that pins the certificate's hash works.
	sum := sha256.Sum256(der)
	ob, _, _ = xlink.ToOutbound(fmt.Sprintf("trojan://pw@127.0.0.1:%d?type=tcp&security=tls&sni=xrun.test#t", port))
	var m map[string]any
	json.Unmarshal(ob, &m)
	m["streamSettings"].(map[string]any)["tlsSettings"].(map[string]any)["pinnedPeerCertSha256"] = hex.EncodeToString(sum[:])
	ob, _ = json.Marshal(m)
	in, err = Start(ob, Options{ProxyPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	roundTripTCP(t, in, echo)
}

func TestSocksInbound(t *testing.T) {
	port := startServer(t, map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"}})
	ob, _, _ := xlink.ToOutbound(fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#v", uuid, port))
	in, err := Start(ob, Options{ProxyPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	echo := tcpEcho(t)
	user, pass := in.SocksAuth()
	if len(user) < 8 || len(pass) < 16 {
		t.Fatalf("weak credentials: %q %q", user, pass)
	}
	if a := in.SocksAddr().(*net.TCPAddr); !a.IP.IsLoopback() || a.Port == 0 {
		t.Fatalf("addr %v", a)
	}
	c, err := socks5Connect(in.SocksAddr().String(), user, pass, echo)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	c.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("%q %v", buf, err)
	}
	c.Close()
	if _, err := socks5Connect(in.SocksAddr().String(), user, "wrong", echo); err == nil {
		t.Fatal("wrong password accepted")
	}
}

// socks5Connect is a minimal SOCKS5 client (RFC 1928 and 1929) for an IPv4:port target.
func socks5Connect(proxy, user, pass, target string) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", proxy, 5*time.Second)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fail := func(err error) (net.Conn, error) { c.Close(); return nil, err }
	c.Write([]byte{5, 1, 2})
	r := make([]byte, 2)
	if _, err := io.ReadFull(c, r); err != nil || r[1] != 2 {
		return fail(fmt.Errorf("method: %v %v", r, err))
	}
	req := append([]byte{1, byte(len(user))}, user...)
	req = append(req, byte(len(pass)))
	req = append(req, pass...)
	c.Write(req)
	if _, err := io.ReadFull(c, r); err != nil || r[1] != 0 {
		return fail(fmt.Errorf("auth refused: %v %v", r, err))
	}
	ta, _ := net.ResolveTCPAddr("tcp", target)
	ip := ta.IP.To4()
	c.Write([]byte{5, 1, 0, 1, ip[0], ip[1], ip[2], ip[3], byte(ta.Port >> 8), byte(ta.Port)})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c, rep); err != nil || rep[1] != 0 {
		return fail(fmt.Errorf("connect: %v %v", rep, err))
	}
	return c, nil
}

func TestRoutingDirectAndStats(t *testing.T) {
	// private addresses go direct even when the outbound is dead; nothing is counted on the outbound
	deadPort := freePort(t)
	ob, _, _ := xlink.ToOutbound(fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#dead", uuid, deadPort))
	in, err := Start(ob, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	roundTripTCP(t, in, tcpEcho(t))
	roundTripUDP(t, in, udpEcho(t))
	if d, u := in.Bytes(); d != 0 || u != 0 {
		t.Errorf("Bytes() = %d, %d for direct traffic", d, u)
	}
}

func TestIranRules(t *testing.T) {
	cfg, err := buildConfig(map[string]any{"protocol": "freedom"}, Options{IranDirect: true, DNS: []string{"8.8.8.8"}}, "127.0.0.1", 1080, "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Routing struct {
			Rules []struct {
				IP     []string `json:"ip"`
				Domain []string `json:"domain"`
				In     []string `json:"inboundTag"`
				Out    string   `json:"outboundTag"`
			} `json:"rules"`
		} `json:"routing"`
		Outbounds []struct{ Tag string } `json:"outbounds"`
	}
	if err := json.Unmarshal(cfg, &c); err != nil {
		t.Fatal(err)
	}
	if c.Outbounds[0].Tag != "proxy" {
		t.Error("the proxy must be the first (default) outbound")
	}
	var haveIR, haveDomain, haveDNS, havePrivate bool
	for _, r := range c.Routing.Rules {
		if r.Out != "direct" {
			t.Errorf("rule goes to %q", r.Out)
		}
		haveIR = haveIR || contains(r.IP, "2.144.0.0/14")
		havePrivate = havePrivate || contains(r.IP, "10.0.0.0/8")
		haveDomain = haveDomain || contains(r.Domain, "domain:ir")
		haveDNS = haveDNS || contains(r.In, "dns-in")
	}
	if !haveIR || !haveDomain || !haveDNS || !havePrivate {
		t.Errorf("rules: ir=%v domain=%v dns=%v private=%v", haveIR, haveDomain, haveDNS, havePrivate)
	}
	cfg, _ = buildConfig(map[string]any{"protocol": "freedom"}, Options{}, "127.0.0.1", 1080, "u", "p")
	if strings.Contains(string(cfg), "2.144.0.0/14") || strings.Contains(string(cfg), "domain:ir") {
		t.Error("Iran rules present without IranDirect")
	}
	if n := len(cidrs(iranCIDRs)); n < 1000 {
		t.Errorf("only %d Iranian ranges", n)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestPinServerKeepsName(t *testing.T) {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return nil, fmt.Errorf("no network in tests")
	}}
	ob := map[string]any{"protocol": "vless", "settings": map[string]any{"vnext": []any{map[string]any{"address": "localhost", "port": 443}}},
		"streamSettings": map[string]any{"security": "tls", "tlsSettings": map[string]any{}, "wsSettings": map[string]any{"path": "/"}}}
	// "localhost" resolves through /etc/hosts without the dialer
	if err := pinServer(ob, r); err != nil {
		t.Skipf("cannot resolve localhost here: %v", err)
	}
	n := serverNode(ob)
	if a, _ := n["address"].(string); a != "127.0.0.1" && a != "::1" {
		t.Errorf("address = %v", n["address"])
	}
	ss := ob["streamSettings"].(map[string]any)
	if ss["tlsSettings"].(map[string]any)["serverName"] != "localhost" || ss["wsSettings"].(map[string]any)["host"] != "localhost" {
		t.Errorf("the name was lost: %v", ss)
	}
}

func TestCloseTwiceAndParallel(t *testing.T) {
	port := startServer(t, map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"}})
	ob, _, _ := xlink.ToOutbound(fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#v", uuid, port))
	echo := tcpEcho(t)
	var wg sync.WaitGroup
	for range 3 { // several instances at once (a speed test next to a running tunnel)
		wg.Add(1)
		go func() {
			defer wg.Done()
			in, err := Start(ob, Options{ProxyPrivate: true})
			if err != nil {
				t.Error(err)
				return
			}
			roundTripTCP(t, in, echo)
			in.Close()
			in.Close()
		}()
	}
	wg.Wait()
}

func b64(s string) string    { return strings.TrimRight(base64Std(s), "") }
func b64url(s string) string { return base64URLRaw(s) }

// Callers (the TUN stack, http.Transport) cancel their dial context once Dial has returned; the connection must
// outlive it.
func TestConnectionOutlivesTheDialContext(t *testing.T) {
	port := startServer(t, map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"}})
	ob, _, _ := xlink.ToOutbound(fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#v", uuid, port))
	in, err := Start(ob, Options{ProxyPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	for _, nw := range []string{"tcp", "udp"} {
		echo := tcpEcho(t)
		if nw == "udp" {
			echo = udpEcho(t)
		}
		ctx, cancel := context.WithCancel(context.Background())
		c, err := in.Dial(ctx, nw, echo)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		time.Sleep(50 * time.Millisecond)
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write([]byte("still here")); err != nil {
			t.Fatal(nw, err)
		}
		buf := make([]byte, 20)
		if n, err := c.Read(buf); err != nil || string(buf[:n]) != "still here" {
			t.Fatalf("%s: %q %v", nw, buf[:n], err)
		}
		c.Close()
	}
}

func TestSocksNoAuth(t *testing.T) {
	port := startServer(t, map[string]any{"protocol": "vless", "settings": map[string]any{"clients": []any{map[string]any{"id": uuid}}, "decryption": "none"}})
	ob, _, _ := xlink.ToOutbound(fmt.Sprintf("vless://%s@127.0.0.1:%d?type=tcp&encryption=none&security=none#v", uuid, port))
	in, err := Start(ob, Options{ProxyPrivate: true, SocksNoAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	c, err := net.Dial("tcp", in.SocksAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte{5, 1, 0})
	r := make([]byte, 2)
	if _, err := io.ReadFull(c, r); err != nil || r[0] != 5 || r[1] != 0 {
		t.Fatalf("method reply %v %v", r, err)
	}
}
