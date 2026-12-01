// Package xlink turns one share link (vless://, vmess://, trojan://, ss://) or one
// 3x-ui JSON subscription entry (a whole Xray config object) into the JSON of a
// single Xray outbound tagged "proxy". The links are the ones 3x-ui, v2rayNG and
// Hiddify write; the JSON is what Xray's own config loader reads, so the runner
// (package xrun) needs no second description of the server.
//
// The result is deterministic (map keys are sorted by encoding/json), which keeps
// golden tests and the stored profile stable.
package xlink

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Tag is the outbound tag every result carries; the runner routes to it.
const Tag = "proxy"

// MaxLink is the longest link or JSON entry accepted.
const MaxLink = 256 << 10

// Meta describes the server a link points at (for the profile list).
type Meta struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"` // vless, vmess, trojan, shadowsocks
	Address  string `json:"address"`
	Port     int    `json:"port"`
	// Transport is the network: tcp, ws, grpc, httpupgrade, xhttp, kcp.
	Transport string `json:"transport"`
	// Security is none, tls or reality.
	Security string `json:"security"`
}

// ErrUnsupported marks a protocol or option the embedded core cannot run.
var ErrUnsupported = errors.New("unsupported")

// ToOutbound converts a link, or a JSON config object, to an Xray outbound.
func ToOutbound(link string) (json.RawMessage, Meta, error) {
	link = strings.TrimSpace(link)
	if link == "" {
		return nil, Meta{}, errors.New("xlink: empty link")
	}
	if len(link) > MaxLink {
		return nil, Meta{}, errors.New("xlink: link too long")
	}
	if link[0] == '{' {
		return fromConfig(link)
	}
	i := strings.Index(link, "://")
	if i <= 0 {
		return nil, Meta{}, errors.New("xlink: not a share link")
	}
	var (
		out map[string]any
		m   Meta
		err error
	)
	switch scheme := strings.ToLower(link[:i]); scheme {
	case "vless", "trojan":
		out, m, err = fromURL(scheme, link)
	case "vmess":
		out, m, err = fromVMess(link)
	case "ss":
		out, m, err = fromSS(link)
	case "hysteria2", "hy2", "tuic", "hysteria", "wireguard", "socks", "http":
		return nil, Meta{}, fmt.Errorf("xlink: %s links: %w", scheme, ErrUnsupported)
	default:
		return nil, Meta{}, fmt.Errorf("xlink: unknown scheme %q", scheme)
	}
	if err != nil {
		return nil, Meta{}, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, Meta{}, err
	}
	return b, m, nil
}

// ---- vless / trojan ----

func fromURL(scheme, link string) (map[string]any, Meta, error) {
	rest := link[len(scheme)+3:]
	rest, frag, _ := strings.Cut(rest, "#")
	rest, query, _ := strings.Cut(rest, "?")
	rest = strings.TrimRight(rest, "/")
	at := strings.LastIndex(rest, "@")
	if at <= 0 {
		return nil, Meta{}, fmt.Errorf("xlink: %s link without user", scheme)
	}
	user, err := url.PathUnescape(rest[:at])
	if err != nil || user == "" {
		return nil, Meta{}, fmt.Errorf("xlink: %s link: bad user", scheme)
	}
	host, port, err := splitHostPort(rest[at+1:])
	if err != nil {
		return nil, Meta{}, err
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return nil, Meta{}, fmt.Errorf("xlink: %s link: bad query", scheme)
	}
	get := func(k string) string { return strings.TrimSpace(q.Get(k)) }
	defSec := "none"
	if scheme == "trojan" {
		defSec = "tls" // a trojan link without security is TLS in every client
	}
	ss, tr, sec, err := streamSettings(get, defSec)
	if err != nil {
		return nil, Meta{}, err
	}
	m := Meta{Name: unescape(frag), Address: host, Port: port, Transport: tr, Security: sec}
	out := map[string]any{"tag": Tag}
	switch scheme {
	case "vless":
		m.Protocol = "vless"
		enc := get("encryption")
		if enc == "" {
			enc = "none"
		}
		u := map[string]any{"id": user, "encryption": enc, "level": 0}
		if f := get("flow"); f != "" {
			u["flow"] = f
		}
		out["protocol"] = "vless"
		out["settings"] = map[string]any{"vnext": []any{map[string]any{"address": host, "port": port, "users": []any{u}}}}
	case "trojan":
		m.Protocol = "trojan"
		s := map[string]any{"address": host, "port": port, "password": user, "level": 0}
		if f := get("flow"); f != "" {
			s["flow"] = f
		}
		out["protocol"] = "trojan"
		out["settings"] = map[string]any{"servers": []any{s}}
	}
	if ss != nil {
		out["streamSettings"] = ss
	}
	return out, m, nil
}

// streamSettings builds the streamSettings object from link parameters. It returns nil when everything is
// the default (plain tcp, no security).
func streamSettings(get func(string) string, defSecurity string) (map[string]any, string, string, error) {
	ss := map[string]any{}
	netw := strings.ToLower(get("type"))
	if netw == "" {
		netw = "tcp"
	}
	sec := strings.ToLower(get("security"))
	if sec == "" {
		sec = defSecurity
	}
	host, path := get("host"), get("path")
	switch netw {
	case "tcp", "raw":
		netw = "tcp"
		if get("headerType") == "http" {
			req := map[string]any{"path": splitList(orStr(path, "/")), "headers": map[string]any{}}
			if host != "" {
				req["headers"] = map[string]any{"Host": splitList(host)}
			}
			ss["tcpSettings"] = map[string]any{"header": map[string]any{"type": "http", "request": req}}
		} else if h := get("headerType"); h != "" && h != "none" {
			return nil, "", "", fmt.Errorf("xlink: tcp headerType %q: %w", h, ErrUnsupported)
		}
	case "ws", "websocket":
		netw = "ws"
		w := map[string]any{}
		if path != "" {
			w["path"] = path
		}
		if host != "" {
			w["host"] = host
		}
		ss["wsSettings"] = w
	case "grpc":
		g := map[string]any{"serviceName": get("serviceName"), "multiMode": strings.EqualFold(get("mode"), "multi")}
		if a := get("authority"); a != "" {
			g["authority"] = a
		}
		ss["grpcSettings"] = g
	case "httpupgrade":
		h := map[string]any{}
		if path != "" {
			h["path"] = path
		}
		if host != "" {
			h["host"] = host
		}
		ss["httpupgradeSettings"] = h
	case "xhttp", "splithttp":
		netw = "xhttp"
		x := map[string]any{}
		if path != "" {
			x["path"] = path
		}
		if host != "" {
			x["host"] = host
		}
		if mode := get("mode"); mode != "" {
			x["mode"] = mode
		}
		if e := get("extra"); e != "" {
			var obj map[string]any
			if err := json.Unmarshal([]byte(e), &obj); err != nil {
				return nil, "", "", errors.New("xlink: xhttp extra is not a JSON object")
			}
			x["extra"] = obj
		}
		ss["xhttpSettings"] = x
	case "kcp", "mkcp":
		netw = "kcp"
		if h := get("headerType"); h != "" && h != "none" {
			return nil, "", "", fmt.Errorf("xlink: kcp headerType %q: %w", h, ErrUnsupported)
		}
		if get("seed") != "" {
			return nil, "", "", fmt.Errorf("xlink: kcp seed: %w", ErrUnsupported)
		}
		ss["kcpSettings"] = map[string]any{}
	default:
		return nil, "", "", fmt.Errorf("xlink: transport %q: %w", netw, ErrUnsupported)
	}
	ss["network"] = netw
	if fm := get("fm"); fm != "" {
		var obj map[string]any
		if err := json.Unmarshal([]byte(fm), &obj); err != nil {
			return nil, "", "", errors.New("xlink: fm is not a JSON object")
		}
		ss["finalmask"] = obj
	}
	switch sec {
	case "none", "":
		sec = "none"
	case "tls":
		t := map[string]any{}
		if v := get("sni"); v != "" {
			t["serverName"] = v
		}
		if v := get("fp"); v != "" {
			t["fingerprint"] = v
		}
		if v := get("alpn"); v != "" {
			t["alpn"] = splitList(v)
		}
		if v := get("ech"); v != "" {
			t["echConfigList"] = v
		}
		if v := get("pcs"); v != "" {
			t["pinnedPeerCertSha256"] = v
		}
		if v := get("vcn"); v != "" {
			t["verifyPeerCertByName"] = v
		}
		// allowInsecure / insecure are ignored on purpose: Xray 26 removed the option, and the certificate
		// is always verified.
		ss["security"] = "tls"
		ss["tlsSettings"] = t
	case "reality":
		pbk := get("pbk")
		if pbk == "" {
			return nil, "", "", errors.New("xlink: reality link without pbk")
		}
		r := map[string]any{"publicKey": pbk, "fingerprint": orStr(get("fp"), "chrome")}
		if v := get("sni"); v != "" {
			r["serverName"] = v
		}
		if v := get("sid"); v != "" {
			r["shortId"] = v
		}
		if v := get("spx"); v != "" {
			r["spiderX"] = v
		}
		if v := get("pqv"); v != "" {
			r["mldsa65Verify"] = v
		}
		ss["security"] = "reality"
		ss["realitySettings"] = r
	default:
		return nil, "", "", fmt.Errorf("xlink: security %q: %w", sec, ErrUnsupported)
	}
	if netw == "tcp" && sec == "none" && len(ss) == 1 {
		return nil, netw, sec, nil
	}
	return ss, netw, sec, nil
}

// ---- vmess ----

func fromVMess(link string) (map[string]any, Meta, error) {
	body, frag, _ := strings.Cut(link[len("vmess://"):], "#")
	raw, ok := b64(body)
	if !ok {
		return nil, Meta{}, errors.New("xlink: vmess link is not base64")
	}
	var v struct {
		PS   string `json:"ps"`
		Add  string `json:"add"`
		Port any    `json:"port"`
		ID   string `json:"id"`
		Scy  string `json:"scy"`
		Net  string `json:"net"`
		Type string `json:"type"`
		Host string `json:"host"`
		Path string `json:"path"`
		TLS  string `json:"tls"`
		SNI  string `json:"sni"`
		ALPN string `json:"alpn"`
		FP   string `json:"fp"`
		// 3x-ui and v2rayN extras that mirror the URL parameters.
		ServiceName string `json:"serviceName"`
		Mode        string `json:"mode"`
		Authority   string `json:"authority"`
		Extra       string `json:"extra"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, Meta{}, errors.New("xlink: vmess link is not JSON")
	}
	port, err := toPort(v.Port)
	if err != nil {
		return nil, Meta{}, err
	}
	host := strings.Trim(strings.TrimSpace(v.Add), "[]")
	if host == "" || v.ID == "" {
		return nil, Meta{}, errors.New("xlink: vmess link without address or id")
	}
	params := map[string]string{
		"type": v.Net, "headerType": v.Type, "host": v.Host, "path": v.Path, "security": v.TLS,
		"sni": v.SNI, "alpn": v.ALPN, "fp": v.FP, "serviceName": v.ServiceName, "mode": v.Mode,
		"authority": v.Authority, "extra": v.Extra,
	}
	if v.Net == "grpc" && v.ServiceName == "" {
		params["serviceName"] = v.Path // v2rayN keeps the service name in "path"
	}
	if v.Net == "grpc" && params["mode"] == "" && v.Type == "multi" {
		params["mode"] = "multi"
	}
	if params["security"] == "none" {
		params["security"] = ""
	}
	ss, tr, sec, err := streamSettings(func(k string) string { return strings.TrimSpace(params[k]) }, "none")
	if err != nil {
		return nil, Meta{}, err
	}
	scy := orStr(v.Scy, "auto")
	user := map[string]any{"id": v.ID, "alterId": 0, "security": scy, "level": 0}
	out := map[string]any{
		"tag": Tag, "protocol": "vmess",
		"settings": map[string]any{"vnext": []any{map[string]any{"address": host, "port": port, "users": []any{user}}}},
	}
	if ss != nil {
		out["streamSettings"] = ss
	}
	name := orStr(strings.TrimSpace(v.PS), unescape(frag))
	return out, Meta{Name: name, Protocol: "vmess", Address: host, Port: port, Transport: tr, Security: sec}, nil
}

// ---- shadowsocks ----

func fromSS(link string) (map[string]any, Meta, error) {
	rest, frag, _ := strings.Cut(link[len("ss://"):], "#")
	rest, query, _ := strings.Cut(rest, "?")
	rest = strings.TrimRight(rest, "/")
	var method, pass, hostport string
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		cred := rest[:at]
		hostport = rest[at+1:]
		if b, ok := b64(cred); ok && strings.Contains(string(b), ":") {
			cred = string(b)
		} else if d, err := url.PathUnescape(cred); err == nil {
			cred = d // SIP002 for the 2022 ciphers: method:key, percent-encoded
		}
		var ok bool
		method, pass, ok = strings.Cut(cred, ":")
		if !ok {
			return nil, Meta{}, errors.New("xlink: ss link without method:password")
		}
	} else {
		b, ok := b64(rest)
		if !ok {
			return nil, Meta{}, errors.New("xlink: ss link is not base64")
		}
		s := string(b)
		at := strings.LastIndex(s, "@")
		if at < 0 {
			return nil, Meta{}, errors.New("xlink: ss link without host")
		}
		hostport = s[at+1:]
		method, pass, ok = strings.Cut(s[:at], ":")
		if !ok {
			return nil, Meta{}, errors.New("xlink: ss link without method:password")
		}
	}
	host, port, err := splitHostPort(hostport)
	if err != nil {
		return nil, Meta{}, err
	}
	method = strings.ToLower(strings.TrimSpace(method))
	if method == "" || pass == "" {
		return nil, Meta{}, errors.New("xlink: ss link without method or password")
	}
	q, _ := url.ParseQuery(query)
	out := map[string]any{"tag": Tag, "protocol": "shadowsocks"}
	s := map[string]any{"address": host, "port": port, "method": method, "password": pass, "level": 0}
	m := Meta{Name: unescape(frag), Protocol: "shadowsocks", Address: host, Port: port, Transport: "tcp", Security: "none"}
	if plugin := q.Get("plugin"); plugin != "" {
		return nil, Meta{}, fmt.Errorf("xlink: ss plugin %q: %w", strings.SplitN(plugin, ";", 2)[0], ErrUnsupported)
	}
	if q.Get("type") != "" || q.Get("security") != "" {
		// Some panels (3x-ui) put the stream settings on ss links too.
		get := func(k string) string { return strings.TrimSpace(q.Get(k)) }
		ss, tr, sec, err := streamSettings(get, "none")
		if err != nil {
			return nil, Meta{}, err
		}
		if ss != nil {
			out["streamSettings"] = ss
		}
		m.Transport, m.Security = tr, sec
	}
	out["settings"] = map[string]any{"servers": []any{s}}
	return out, m, nil
}

// ---- JSON config entry ----

// fromConfig takes the first proxy outbound of a whole Xray config: the one tagged "proxy", else the first whose
// protocol is not freedom, blackhole, dns, loopback. Its other outbounds are dropped.
func fromConfig(text string) (json.RawMessage, Meta, error) {
	var cfg struct {
		Remarks   string            `json:"remarks"`
		Outbounds []json.RawMessage `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(text), &cfg); err != nil {
		return nil, Meta{}, errors.New("xlink: not a JSON config")
	}
	var pick map[string]any
	for _, raw := range cfg.Outbounds {
		var o map[string]any
		if json.Unmarshal(raw, &o) != nil {
			continue
		}
		proto, _ := o["protocol"].(string)
		switch proto {
		case "freedom", "blackhole", "dns", "loopback", "":
			continue
		}
		if tag, _ := o["tag"].(string); tag == Tag {
			pick = o
			break
		}
		if pick == nil {
			pick = o
		}
	}
	if pick == nil {
		return nil, Meta{}, errors.New("xlink: no proxy outbound in the config")
	}
	proto, _ := pick["protocol"].(string)
	switch proto {
	case "vless", "vmess", "trojan", "shadowsocks":
	default:
		return nil, Meta{}, fmt.Errorf("xlink: outbound protocol %q: %w", proto, ErrUnsupported)
	}
	pick["tag"] = Tag
	// The panel's config may chain through "dialerProxy" or "mux" settings that point at its other outbounds.
	if ss, ok := pick["streamSettings"].(map[string]any); ok {
		if so, ok := ss["sockopt"].(map[string]any); ok {
			delete(so, "dialerProxy")
			if len(so) == 0 {
				delete(ss, "sockopt")
			}
		}
	}
	m := Meta{Name: strings.TrimSpace(cfg.Remarks), Protocol: proto, Transport: "tcp", Security: "none"}
	m.Address, m.Port = outboundAddr(pick)
	if ss, ok := pick["streamSettings"].(map[string]any); ok {
		if n, _ := ss["network"].(string); n != "" {
			m.Transport = strings.ToLower(n)
			switch m.Transport {
			case "raw":
				m.Transport = "tcp"
			case "websocket":
				m.Transport = "ws"
			case "splithttp":
				m.Transport = "xhttp"
			}
		}
		if s, _ := ss["security"].(string); s != "" {
			m.Security = strings.ToLower(s)
		}
	}
	if m.Address == "" || m.Port == 0 {
		return nil, Meta{}, errors.New("xlink: the proxy outbound has no address")
	}
	b, err := json.Marshal(pick)
	if err != nil {
		return nil, Meta{}, err
	}
	return b, m, nil
}

// outboundAddr reads address and port from the flat form (address, port) or from vnext / servers.
func outboundAddr(o map[string]any) (string, int) {
	s, _ := o["settings"].(map[string]any)
	if s == nil {
		return "", 0
	}
	node := s
	for _, k := range []string{"vnext", "servers"} {
		if arr, ok := s[k].([]any); ok && len(arr) > 0 {
			if n, ok := arr[0].(map[string]any); ok {
				node = n
			}
		}
	}
	addr, _ := node["address"].(string)
	port, _ := toPort(node["port"])
	return addr, port
}

// ---- helpers ----

func splitHostPort(s string) (string, int, error) {
	s = strings.TrimSpace(s)
	host, ps, err := net.SplitHostPort(s)
	if err != nil {
		return "", 0, fmt.Errorf("xlink: bad host:port %q", redact(s))
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port < 1 || port > 65535 || host == "" {
		return "", 0, fmt.Errorf("xlink: bad port in %q", redact(s))
	}
	return host, port, nil
}

func redact(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

func toPort(v any) (int, error) {
	var p int
	switch x := v.(type) {
	case float64:
		p = int(x)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil {
			return 0, errors.New("xlink: bad port")
		}
		p = n
	default:
		return 0, errors.New("xlink: missing port")
	}
	if p < 1 || p > 65535 {
		return 0, errors.New("xlink: port out of range")
	}
	return p, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func b64(s string) ([]byte, bool) {
	s = strings.TrimRight(strings.Join(strings.Fields(s), ""), "=")
	if s == "" {
		return nil, false
	}
	// Percent-encoded padding or characters (some clients URL-encode the whole body).
	if strings.Contains(s, "%") {
		if d, err := url.PathUnescape(s); err == nil {
			s = strings.TrimRight(d, "=")
		}
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return bytes.TrimSpace(b), true
		}
	}
	return nil, false
}

func unescape(s string) string {
	if n, err := url.PathUnescape(s); err == nil {
		return strings.TrimSpace(n)
	}
	return strings.TrimSpace(s)
}

func orStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
