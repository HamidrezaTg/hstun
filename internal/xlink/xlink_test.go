package xlink

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const uuid = "5783a3e7-e373-51cd-8642-c83782b807c5"

// vmessLink builds a vmess:// link the way 3x-ui does (base64 of an indented JSON object).
func vmessLink(v string) string {
	return "vmess://" + base64.StdEncoding.EncodeToString([]byte(v))
}

// The links are written in 3x-ui's exact format (parameter order and escaping included).
var goldens = []struct {
	name string
	link string
	meta Meta
}{
	{"vless-tcp-reality-vision",
		"vless://" + uuid + "@203.0.113.7:443?type=tcp&encryption=none&security=reality&pbk=Zo3sBUoDkq8WBmM0Gwg0X0cLpKkP1Y3Zt3nQwq0sT2g&fp=chrome&sni=www.google.com&sid=6ba85179e30d4fc2&spx=%2F&flow=xtls-rprx-vision#Jery-reality-abcd1234",
		Meta{"Jery-reality-abcd1234", "vless", "203.0.113.7", 443, "tcp", "reality"}},
	{"vless-ws-tls",
		"vless://" + uuid + "@img.example.org:443?type=ws&encryption=none&path=%2Fws%3Fed%3D2048&host=img.example.org&security=tls&fp=chrome&alpn=h2%2Chttp%2F1.1&sni=img.example.org#CDN%20WS-user1",
		Meta{"CDN WS-user1", "vless", "img.example.org", 443, "ws", "tls"}},
	{"vless-grpc-tls",
		"vless://" + uuid + "@g.example.org:8443?type=grpc&serviceName=svc&authority=&mode=multi&encryption=none&security=tls&fp=firefox&sni=g.example.org#grpc",
		Meta{"grpc", "vless", "g.example.org", 8443, "grpc", "tls"}},
	{"vless-httpupgrade-tls",
		"vless://" + uuid + "@hu.example.org:443?type=httpupgrade&encryption=none&path=%2Fup&host=hu.example.org&security=tls&sni=hu.example.org#hu",
		Meta{"hu", "vless", "hu.example.org", 443, "httpupgrade", "tls"}},
	{"vless-xhttp-tls-extra",
		"vless://" + uuid + "@x.example.org:443?type=xhttp&encryption=none&path=%2Fx&host=x.example.org&mode=packet-up&extra=%7B%22xPaddingBytes%22%3A%22100-1000%22%2C%22noSSEHeader%22%3Atrue%7D&security=tls&fp=chrome&alpn=h2&sni=x.example.org#xhttp",
		Meta{"xhttp", "vless", "x.example.org", 443, "xhttp", "tls"}},
	{"vless-tcp-http-header",
		"vless://" + uuid + "@[2001:db8::7]:8080?type=tcp&encryption=none&headerType=http&path=%2Fa%2C%2Fb&host=a.example.org%2Cb.example.org&security=none#v6",
		Meta{"v6", "vless", "2001:db8::7", 8080, "tcp", "none"}},
	{"vless-tcp-none",
		"vless://" + uuid + "@198.51.100.4:8080?type=tcp&encryption=none&security=none#plain",
		Meta{"plain", "vless", "198.51.100.4", 8080, "tcp", "none"}},
	{"vless-kcp",
		"vless://" + uuid + "@198.51.100.4:9000?type=kcp&encryption=none&headerType=none&security=none#kcp",
		Meta{"kcp", "vless", "198.51.100.4", 9000, "kcp", "none"}},
	{"vless-encryption-pq",
		"vless://" + uuid + "@203.0.113.9:443?type=tcp&encryption=mlkem768x25519plus.native.0rtt.AAAA&security=none&flow=xtls-rprx-vision#enc",
		Meta{"enc", "vless", "203.0.113.9", 443, "tcp", "none"}},
	{"vmess-ws-tls",
		vmessLink(`{"v":"2","ps":"vmess-ws-user","add":"vm.example.org","port":443,"id":"` + uuid + `","scy":"auto","net":"ws","type":"none","host":"vm.example.org","path":"/vm","tls":"tls","sni":"vm.example.org","alpn":"h2,http/1.1","fp":"chrome","aid":0}`),
		Meta{"vmess-ws-user", "vmess", "vm.example.org", 443, "ws", "tls"}},
	{"vmess-tcp-none",
		vmessLink(`{"v":"2","ps":"vmess-plain","add":"203.0.113.50","port":"10086","id":"` + uuid + `","scy":"aes-128-gcm","net":"tcp","type":"none","host":"","path":"","tls":"none","aid":"0"}`),
		Meta{"vmess-plain", "vmess", "203.0.113.50", 10086, "tcp", "none"}},
	{"vmess-grpc",
		vmessLink(`{"v":"2","ps":"vmess-grpc","add":"vg.example.org","port":443,"id":"` + uuid + `","scy":"auto","net":"grpc","type":"multi","host":"","path":"svc2","tls":"tls","sni":"vg.example.org"}`),
		Meta{"vmess-grpc", "vmess", "vg.example.org", 443, "grpc", "tls"}},
	{"trojan-tcp-tls",
		"trojan://s3cr%40t%3Apass@tr.example.org:443?type=tcp&security=tls&fp=chrome&alpn=h2%2Chttp%2F1.1&sni=tr.example.org#trojan-user",
		Meta{"trojan-user", "trojan", "tr.example.org", 443, "tcp", "tls"}},
	{"trojan-ws-tls",
		"trojan://pw123@tw.example.org:443?type=ws&path=%2Ftr&host=tw.example.org&security=tls&sni=tw.example.org#trojan-ws",
		Meta{"trojan-ws", "trojan", "tw.example.org", 443, "ws", "tls"}},
	{"trojan-reality",
		"trojan://pw123@203.0.113.8:443?type=tcp&security=reality&pbk=Zo3sBUoDkq8WBmM0Gwg0X0cLpKkP1Y3Zt3nQwq0sT2g&fp=chrome&sni=www.microsoft.com&sid=ab&spx=%2F#trojan-reality",
		Meta{"trojan-reality", "trojan", "203.0.113.8", 443, "tcp", "reality"}},
	{"ss-sip002",
		"ss://" + b64url("aes-256-gcm:pa55w0rd") + "@ss.example.org:8388#ss-user",
		Meta{"ss-user", "shadowsocks", "ss.example.org", 8388, "tcp", "none"}},
	{"ss-legacy",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:pw@198.51.100.2:8389")) + "#old%20style",
		Meta{"old style", "shadowsocks", "198.51.100.2", 8389, "tcp", "none"}},
	{"ss-2022",
		"ss://2022-blake3-aes-256-gcm:" + "YctPZ6U7xPPcU%2Bgp3u%2B0tx%2FtRizJN9K8y%2BuKlW2qjlI%3D" + "@203.0.113.3:8388#ss2022",
		Meta{"ss2022", "shadowsocks", "203.0.113.3", 8388, "tcp", "none"}},
	{"json-3xui",
		`{"remarks":"panel-entry","log":{"loglevel":"warning"},"inbounds":[{"tag":"socks","port":10808,"protocol":"socks"}],"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"proxy","protocol":"vless","settings":{"vnext":[{"address":"j.example.org","port":443,"users":[{"id":"` + uuid + `","encryption":"none","flow":"xtls-rprx-vision"}]}]},"streamSettings":{"network":"tcp","security":"reality","realitySettings":{"publicKey":"Zo3sBUoDkq8WBmM0Gwg0X0cLpKkP1Y3Zt3nQwq0sT2g","fingerprint":"chrome","serverName":"www.google.com","shortId":"6ba8","spiderX":"/"},"sockopt":{"dialerProxy":"fragment"}}},{"tag":"block","protocol":"blackhole"}]}`,
		Meta{"panel-entry", "vless", "j.example.org", 443, "tcp", "reality"}},
}

func b64url(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestGolden(t *testing.T) {
	for _, tc := range goldens {
		t.Run(tc.name, func(t *testing.T) {
			out, meta, err := ToOutbound(tc.link)
			if err != nil {
				t.Fatal(err)
			}
			if meta != tc.meta {
				t.Errorf("meta = %+v, want %+v", meta, tc.meta)
			}
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, out, "", "  "); err != nil {
				t.Fatal(err)
			}
			pretty.WriteByte('\n')
			path := filepath.Join("testdata", tc.name+".json")
			if *update {
				if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update and review the file)", err)
			}
			if !bytes.Equal(pretty.Bytes(), want) {
				t.Errorf("output differs from %s:\n%s", path, pretty.String())
			}
			again, _, _ := ToOutbound(tc.link)
			if !bytes.Equal(out, again) {
				t.Error("not deterministic")
			}
		})
	}
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		name, link string
		unsupp     bool
	}{
		{"empty", "", false},
		{"no scheme", "example.org:443", false},
		{"unknown scheme", "gopher://x@y:1", false},
		{"hysteria2", "hysteria2://pw@h.example.org:443?sni=h#h", true},
		{"tuic", "tuic://u:p@h.example.org:443#t", true},
		{"vless no user", "vless://h.example.org:443?type=tcp", false},
		{"vless bad port", "vless://" + uuid + "@h.example.org:99999?type=tcp", false},
		{"vless no port", "vless://" + uuid + "@h.example.org?type=tcp", false},
		{"vless reality no pbk", "vless://" + uuid + "@h.example.org:443?security=reality&sni=x", false},
		{"vless unknown transport", "vless://" + uuid + "@h.example.org:443?type=quic", true},
		{"vless unknown security", "vless://" + uuid + "@h.example.org:443?security=xtls", true},
		{"vless kcp header", "vless://" + uuid + "@h.example.org:443?type=kcp&headerType=wechat-video", true},
		{"vless bad extra", "vless://" + uuid + "@h.example.org:443?type=xhttp&extra=%5B1", false},
		{"vmess not base64", "vmess://!!!", false},
		{"vmess not json", "vmess://" + base64.StdEncoding.EncodeToString([]byte("hello")), false},
		{"vmess no id", vmessLink(`{"add":"h.example.org","port":443}`), false},
		{"vmess bad port", vmessLink(`{"add":"h.example.org","port":0,"id":"x"}`), false},
		{"ss no creds", "ss://@h.example.org:8388", false},
		{"ss bad base64", "ss://%%%", false},
		{"ss plugin", "ss://" + b64url("aes-256-gcm:pw") + "@h.example.org:8388?plugin=v2ray-plugin%3Bhost%3Dx#p", true},
		{"json no outbounds", `{"remarks":"x","outbounds":[{"tag":"d","protocol":"freedom"}]}`, false},
		{"json not json", `{nope`, false},
		{"json hysteria", `{"outbounds":[{"tag":"proxy","protocol":"hysteria","settings":{}}]}`, true},
		{"too long", "vless://" + strings.Repeat("a", MaxLink), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := ToOutbound(tc.link)
			if err == nil {
				t.Fatalf("accepted: %s", out)
			}
			if got := errors.Is(err, ErrUnsupported); got != tc.unsupp {
				t.Errorf("Is(ErrUnsupported) = %v, want %v (%v)", got, tc.unsupp, err)
			}
			if strings.Contains(err.Error(), uuid) {
				t.Errorf("the error leaks the user id: %v", err)
			}
		})
	}
}

func TestJSONPicksFirstProxy(t *testing.T) {
	cfg := `{"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"first","protocol":"trojan","settings":{"servers":[{"address":"a.example.org","port":443,"password":"p"}]}},{"tag":"proxy","protocol":"vmess","settings":{"vnext":[{"address":"b.example.org","port":8443,"users":[{"id":"` + uuid + `"}]}]}}]}`
	out, meta, err := ToOutbound(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Address != "b.example.org" || meta.Protocol != "vmess" || meta.Port != 8443 {
		t.Errorf("meta = %+v", meta)
	}
	if !strings.Contains(string(out), `"tag":"proxy"`) || strings.Contains(string(out), "freedom") {
		t.Errorf("out = %s", out)
	}
	// without a "proxy" tag the first proxy-like outbound wins, and is retagged
	out, meta, err = ToOutbound(`{"outbounds":[{"tag":"direct","protocol":"freedom"},{"tag":"first","protocol":"trojan","settings":{"servers":[{"address":"a.example.org","port":443,"password":"p"}]}}]}`)
	if err != nil || meta.Protocol != "trojan" || !strings.Contains(string(out), `"tag":"proxy"`) {
		t.Errorf("%s %+v %v", out, meta, err)
	}
}

func TestSSBothFormsAgree(t *testing.T) {
	a, _, err := ToOutbound("ss://" + b64url("aes-128-gcm:pw") + "@h.example.org:1234#n")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := ToOutbound("ss://" + base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:pw@h.example.org:1234")) + "#n")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("%s != %s", a, b)
	}
}
