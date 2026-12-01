package xrun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// freeAddr picks the inbound's address: listen is "host:port" or "" (127.0.0.1, random port).
func freeAddr(listen string) (string, int, error) {
	host, port := "127.0.0.1", 0
	if listen != "" {
		h, p, err := net.SplitHostPort(listen)
		if err != nil {
			return "", 0, fmt.Errorf("xrun: SocksListen: %w", err)
		}
		pn, err := strconv.Atoi(p)
		if err != nil || pn < 0 || pn > 65535 {
			return "", 0, errors.New("xrun: SocksListen: bad port")
		}
		if h != "" {
			host = h
		}
		port = pn
	}
	if port != 0 {
		return host, port, nil
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return "", 0, err
	}
	defer l.Close()
	return host, l.Addr().(*net.TCPAddr).Port, nil
}

// pinServer resolves the outbound's server name to an address now (outside the VPN, with r), and keeps the
// name where a client would send it to the server: the TLS server name, the WebSocket / HTTP host. Only when the
// server is a name and r is set; otherwise the core resolves it with the system resolver.
func pinServer(ob map[string]any, r *net.Resolver) error {
	if r == nil {
		return nil
	}
	node := serverNode(ob)
	if node == nil {
		return errors.New("xrun: the outbound has no server")
	}
	name, _ := node["address"].(string)
	if name == "" {
		return errors.New("xrun: the outbound has no server address")
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ips, err := r.LookupNetIP(ctx, "ip", name)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("xrun: cannot resolve the server name: %v", err)
	}
	pick := ips[0]
	for _, ip := range ips {
		if ip.Is4() {
			pick = ip
			break
		}
	}
	node["address"] = pick.Unmap().String()
	ss, _ := ob["streamSettings"].(map[string]any)
	if ss == nil {
		return nil
	}
	setDefault := func(m map[string]any, key string) {
		if m != nil {
			if v, _ := m[key].(string); v == "" {
				m[key] = name
			}
		}
	}
	sub := func(k string) map[string]any { m, _ := ss[k].(map[string]any); return m }
	switch ss["security"] {
	case "tls":
		setDefault(sub("tlsSettings"), "serverName")
	case "reality":
		setDefault(sub("realitySettings"), "serverName")
	}
	for _, k := range []string{"wsSettings", "httpupgradeSettings", "xhttpSettings", "splithttpSettings"} {
		setDefault(sub(k), "host")
	}
	if g := sub("grpcSettings"); g != nil {
		setDefault(g, "authority")
	}
	return nil
}

// serverNode is the object that holds the outbound's address: settings.vnext[0], settings.servers[0] or settings.
func serverNode(ob map[string]any) map[string]any {
	s, _ := ob["settings"].(map[string]any)
	if s == nil {
		return nil
	}
	for _, k := range []string{"vnext", "servers"} {
		if arr, ok := s[k].([]any); ok && len(arr) > 0 {
			if n, ok := arr[0].(map[string]any); ok {
				return n
			}
		}
	}
	return s
}

func cidrs(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// buildConfig assembles the whole Xray config as JSON.
func buildConfig(outbound map[string]any, o Options, host string, port int, user, pass string) ([]byte, error) {
	outbound["tag"] = "proxy"
	rules := []any{}
	direct := func(m map[string]any) {
		m["type"] = "field"
		m["outboundTag"] = "direct"
		rules = append(rules, m)
	}
	cfg := map[string]any{
		"log":   map[string]any{"loglevel": "warning", "access": "none", "error": "none"},
		"stats": map[string]any{},
		"policy": map[string]any{
			"system": map[string]any{"statsOutboundUplink": true, "statsOutboundDownlink": true},
			"levels": map[string]any{"0": map[string]any{"connIdle": 600, "handshake": 8}},
		},
		"inbounds": []any{map[string]any{
			"tag": "in", "listen": host, "port": port, "protocol": "socks",
			"settings": map[string]any{
				"auth": "password", "accounts": []any{map[string]any{"user": user, "pass": pass}},
				"udp": true, "ip": host,
			},
		}},
	}
	if o.SocksNoAuth {
		in := cfg["inbounds"].([]any)[0].(map[string]any)["settings"].(map[string]any)
		in["auth"] = "noauth"
		delete(in, "accounts")
	}
	freedom := map[string]any{"tag": "direct", "protocol": "freedom"}
	if len(o.DNS) > 0 {
		cfg["dns"] = map[string]any{"servers": o.DNS, "tag": "dns-in", "queryStrategy": "UseIP"}
		freedom["settings"] = map[string]any{"domainStrategy": "UseIP"}
		direct(map[string]any{"inboundTag": []string{"dns-in"}})
	}
	if !o.ProxyPrivate {
		direct(map[string]any{"ip": privateCIDRs})
	}
	if o.IranDirect {
		direct(map[string]any{"ip": cidrs(iranCIDRs)})
		direct(map[string]any{"domain": []string{"domain:ir"}})
	}
	cfg["outbounds"] = []any{outbound, freedom, map[string]any{"tag": "block", "protocol": "blackhole"}}
	cfg["routing"] = map[string]any{"domainStrategy": "AsIs", "rules": rules}
	return json.Marshal(cfg)
}
