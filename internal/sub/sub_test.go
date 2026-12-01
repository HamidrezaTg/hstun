package sub

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hstun/internal/pair"
)

const secret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

func hstunLine(t testing.TB, server, user, name string) string {
	t.Helper()
	c := &pair.Code{Server: server, Carrier: "chunk", TLS: "system", Secret: secret, User: user}
	l, err := pair.Line(c.String(), name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

const (
	uuid1 = "b831381d-6324-4d53-ad4f-8cda48b30811"
	uuid2 = "c1b4d3a0-1f2e-4d5c-9a8b-7c6d5e4f3a2b"
	user1 = "ff01aabbccddeeff0000000000000000"
)

func vmessLink(ps string) string {
	j := fmt.Sprintf(`{"v":"2","ps":%q,"add":"vm.example.com","port":"443","id":%q,"aid":"0","net":"ws","tls":"tls"}`, ps, uuid2)
	return "vmess://" + base64.StdEncoding.EncodeToString([]byte(j))
}

func xuiLines(t testing.TB) []string {
	return []string{
		"vless://" + uuid1 + "@cdn.example.com:443?type=ws&security=tls&path=%2Fws&sni=cdn.example.com#Berlin-user1",
		"trojan://pa55word@tj.example.com:443?security=tls#Trojan%20One",
		vmessLink("Vmess One"),
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:sspass")) + "@ss.example.com:8388#SS%20One",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:legacy@old.example.com:8389")) + "#Legacy",
		"hysteria2://hy-pass@hy.example.com:443/?sni=hy.example.com#Hy2",
		"tuic://" + uuid1 + ":tpass@tu.example.com:443?congestion_control=bbr#Tuic",
		hstunLine(t, "ex.example.org:443", user1, "Paris پاریس"),
	}
}

func TestParseForms(t *testing.T) {
	lines := xuiLines(t)
	plain := strings.Join(lines, "\n") + "\n"
	std := base64.StdEncoding.EncodeToString([]byte(plain))
	wrapped := ""
	for i := 0; i < len(std); i += 76 {
		wrapped += std[i:min(i+76, len(std))] + "\r\n"
	}
	forms := map[string]string{
		"plain":      plain,
		"plain-crlf": strings.ReplaceAll(plain, "\n", "\r\n"),
		"std":        std,
		"std-nopad":  strings.TrimRight(std, "="),
		"url":        base64.URLEncoding.EncodeToString([]byte(plain)),
		"url-nopad":  base64.RawURLEncoding.EncodeToString([]byte(plain)),
		"wrapped":    wrapped,
		"bom":        "\xef\xbb\xbf" + plain,
		"blanks":     "\n\n  " + strings.ReplaceAll(plain, "\n", "\n\n") + "  \n",
	}
	for name, body := range forms {
		t.Run(name, func(t *testing.T) {
			r, err := Parse([]byte(body), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Entries) != len(lines) || r.Skipped != 0 {
				t.Fatalf("entries %d skipped %d", len(r.Entries), r.Skipped)
			}
			want := []struct{ kind, name, key string }{
				{"xray", "Berlin-user1", "vless://" + uuid1 + "@cdn.example.com:443"},
				{"xray", "Trojan One", "trojan://pa55word@tj.example.com:443"},
				{"xray", "Vmess One", "vmess://" + uuid2 + "@vm.example.com:443"},
				{"xray", "SS One", "ss://sspass@ss.example.com:8388"},
				{"xray", "Legacy", "ss://legacy@old.example.com:8389"},
				{"xray", "Hy2", "hysteria2://hy-pass@hy.example.com:443"},
				{"xray", "Tuic", "tuic://" + uuid1 + "@tu.example.com:443"},
				{"hstun", "Paris پاریس", "hstun:ex.example.org:443|chunk|" + keyID(t)},
			}
			for i, w := range want {
				e := r.Entries[i]
				if e.Kind != w.kind || e.Name != w.name || e.Key != w.key {
					t.Errorf("entry %d: %+v want %+v", i, e, w)
				}
				if e.Raw != lines[i] {
					t.Errorf("entry %d raw %q", i, e.Raw)
				}
			}
		})
	}
}

func keyID(t testing.TB) string {
	c, err := pair.Parse(hstunLine(t, "ex.example.org:443", user1, ""))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(hstunKey(c), "hstun:ex.example.org:443|chunk|")
}

func TestHstunKeyIgnoresSecretAndName(t *testing.T) {
	a := hstunLine(t, "ex.example.org:443", user1, "A")
	c, _ := pair.Parse(a)
	c.Secret = strings.Repeat("ab", 32)
	b, _ := pair.Line(c.String(), "B")
	ra, _ := Parse([]byte(a), nil)
	rb, _ := Parse([]byte(b), nil)
	if ra.Entries[0].Key != rb.Entries[0].Key || ra.Entries[0].Name == rb.Entries[0].Name {
		t.Fatalf("%+v %+v", ra.Entries, rb.Entries)
	}
	// without a user token the key still has the server and carrier
	c.User = ""
	n, _ := pair.Line(c.String(), "")
	rn, err := Parse([]byte(n), nil)
	if err != nil || rn.Entries[0].Key != "hstun:ex.example.org:443|chunk|-" || rn.Entries[0].Name != "" {
		t.Fatalf("%v %+v", err, rn.Entries)
	}
}

func TestXUIHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte("My VPN شبکه")))
	h.Set("Profile-Update-Interval", "12")
	h.Set("Subscription-Userinfo", "upload=1024; download=2048; total=10737418240; expire=1767225600")
	h.Set("Support-Url", "https://t.me/support")
	h.Set("Profile-Web-Page-Url", "javascript:alert(1)")
	r, err := Parse([]byte(strings.Join(xuiLines(t), "\n")), h)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "My VPN شبکه" || r.Interval != 12*time.Hour || r.SupportURL != "https://t.me/support" || r.WebPageURL != "" {
		t.Fatalf("%+v", r)
	}
	if u := r.Userinfo; u == nil || u.Upload != 1024 || u.Download != 2048 || u.Total != 10737418240 || u.Expire != 1767225600 {
		t.Fatalf("%+v", r.Userinfo)
	}
}

func TestHeaderVariants(t *testing.T) {
	for _, tc := range []struct {
		name  string
		h     map[string]string
		title string
		iv    time.Duration
		ui    *Userinfo
		hasUI bool
	}{
		{"none", nil, "", 0, nil, false},
		{"plain title", map[string]string{"profile-title": "  Plain  "}, "Plain", 0, nil, false},
		{"bad base64 title", map[string]string{"Profile-Title": "base64:!!!"}, "", 0, nil, false},
		{"fractional interval", map[string]string{"Profile-Update-Interval": "0.5"}, "", 30 * time.Minute, nil, false},
		{"bad interval", map[string]string{"Profile-Update-Interval": "soon"}, "", 0, nil, false},
		{"negative interval", map[string]string{"Profile-Update-Interval": "-3"}, "", 0, nil, false},
		{"huge interval", map[string]string{"Profile-Update-Interval": "1e9"}, "", 0, nil, false},
		{"userinfo partial", map[string]string{"Subscription-Userinfo": "download=5"}, "", 0, &Userinfo{Download: 5}, true},
		{"userinfo sci", map[string]string{"Subscription-Userinfo": "total=1.5e9;expire=0"}, "", 0, &Userinfo{Total: 1500000000}, true},
		{"userinfo junk", map[string]string{"Subscription-Userinfo": "banana"}, "", 0, nil, false},
		{"userinfo negative", map[string]string{"Subscription-Userinfo": "total=-1"}, "", 0, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range tc.h {
				h.Set(k, v)
			}
			r, err := Parse([]byte(hstunLine(t, "a.example.org:443", "", "x")), h)
			if err != nil {
				t.Fatal(err)
			}
			if r.Title != tc.title || r.Interval != tc.iv {
				t.Fatalf("%+v", r)
			}
			if tc.hasUI != (r.Userinfo != nil) || (tc.hasUI && *r.Userinfo != *tc.ui) {
				t.Fatalf("userinfo %+v", r.Userinfo)
			}
		})
	}
}

func TestBodyComments(t *testing.T) {
	body := "#profile-title: From Body\n#profile-update-interval: 6\n# Subscription-Userinfo: upload=1; download=2; total=3; expire=4\n# just a comment\n" +
		hstunLine(t, "a.example.org:443", "", "x") + "\n"
	r, err := Parse([]byte(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "From Body" || r.Interval != 6*time.Hour || r.Userinfo == nil || r.Userinfo.Expire != 4 || r.Skipped != 0 {
		t.Fatalf("%+v", r)
	}
	// real headers win
	h := http.Header{}
	h.Set("Profile-Title", "From Header")
	r, _ = Parse([]byte(body), h)
	if r.Title != "From Header" || r.Interval != 6*time.Hour {
		t.Fatalf("%+v", r)
	}
	// comments survive base64 too
	r, err = Parse([]byte(base64.StdEncoding.EncodeToString([]byte(body))), nil)
	if err != nil || r.Title != "From Body" {
		t.Fatalf("%v %+v", err, r)
	}
}

const xuiJSON = `[
 {"remarks":"Berlin-user1","log":{"loglevel":"warning"},"inbounds":[{"tag":"socks","port":10808,"protocol":"socks","listen":"127.0.0.1"}],
  "outbounds":[{"tag":"proxy","protocol":"vless","settings":{"vnext":[{"address":"cdn.example.com","port":443,"users":[{"id":"` + uuid1 + `","encryption":"none","flow":""}]}]},
   "streamSettings":{"network":"ws","security":"tls","wsSettings":{"path":"/ws"}}},{"tag":"direct","protocol":"freedom"},{"tag":"block","protocol":"blackhole"}]},
 {"remarks":"Trojan","outbounds":[{"protocol":"freedom"},{"protocol":"trojan","settings":{"servers":[{"address":"tj.example.com","port":443,"password":"pw"}]}}]},
 {"remarks":"Flat","outbounds":[{"protocol":"vless","settings":{"address":"flat.example.com","port":8443,"id":"` + uuid2 + `"}}]},
 {"remarks":"NoOutbounds"},
 {"remarks":"OnlyDirect","outbounds":[{"protocol":"freedom"}]},
 "garbage"
]`

func TestJSONSub(t *testing.T) {
	r, err := Parse([]byte(xuiJSON), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 4 || r.Skipped != 2 {
		t.Fatalf("%d entries, %d skipped", len(r.Entries), r.Skipped)
	}
	wantKeys := []string{"vless://" + uuid1 + "@cdn.example.com:443", "trojan://pw@tj.example.com:443", "vless://" + uuid2 + "@flat.example.com:8443"}
	for i, k := range wantKeys {
		if r.Entries[i].Key != k || r.Entries[i].Kind != "xray" {
			t.Errorf("%d: %+v", i, r.Entries[i])
		}
	}
	if r.Entries[0].Name != "Berlin-user1" || !strings.Contains(r.Entries[0].Raw, `"protocol":"vless"`) {
		t.Fatalf("%+v", r.Entries[0])
	}
	if !strings.HasPrefix(r.Entries[3].Key, "xray-json:") {
		t.Fatalf("fallback key %q", r.Entries[3].Key)
	}
	// one object, and base64 of a JSON array
	one, err := Parse([]byte(`{"remarks":"One","outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"a","port":1,"users":[{"id":"u"}]}]}}]}`), nil)
	if err != nil || len(one.Entries) != 1 || one.Entries[0].Key != "vless://u@a:1" {
		t.Fatalf("%v %+v", err, one)
	}
	b, err := Parse([]byte(base64.StdEncoding.EncodeToString([]byte(xuiJSON))), nil)
	if err != nil || len(b.Entries) != 4 {
		t.Fatalf("base64 json: %v %+v", err, b)
	}
}

func TestSkippedAndDuplicates(t *testing.T) {
	good := hstunLine(t, "a.example.org:443", "", "a")
	body := strings.Join([]string{
		good, good, // duplicate key
		"http://example.com/not-a-proxy",
		"vless://",
		"vmess://not-base64!!",
		"vmess://" + base64.StdEncoding.EncodeToString([]byte("not json")),
		"ss://nothing",
		"hstun://AAAA#broken",
		"hstun://" + strings.Repeat("A", 10),
		"just words",
		"vless://" + uuid1 + "@ok.example.com:443#fine",
	}, "\n")
	r, err := Parse([]byte(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 2 || r.Skipped != 9 {
		t.Fatalf("%d entries, %d skipped: %+v", len(r.Entries), r.Skipped, r.Entries)
	}
}

func TestBrokenInput(t *testing.T) {
	for name, body := range map[string]string{
		"empty":        "",
		"spaces":       "  \n\t ",
		"html":         "<html><body>Login</body></html>",
		"words":        "hello world",
		"base64 junk":  "aGVsbG8gd29ybGQ=",
		"base64 bytes": base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00, 0x01}),
		"truncated":    `[{"outbounds":[{"protocol":"vless"`,
		"json empty":   `[]`,
		"json null":    `null`,
		"number":       `123`,
		"nul":          "\x00\x00\x00",
	} {
		t.Run(name, func(t *testing.T) {
			r, err := Parse([]byte(body), nil)
			if err == nil || len(r.Entries) != 0 {
				t.Fatalf("accepted: %+v", r)
			}
		})
	}
}

func TestCaps(t *testing.T) {
	if _, err := Parse(make([]byte, MaxBody+1), nil); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("oversize: %v", err)
	}
	line := "vless://" + uuid1 + "@h%d.example.com:443#n"
	var b strings.Builder
	for i := 0; i < MaxEntries+50; i++ {
		fmt.Fprintf(&b, line+"\n", i)
	}
	r, err := Parse([]byte(b.String()), nil)
	if err != nil || len(r.Entries) != MaxEntries || r.Skipped != 50 {
		t.Fatalf("%v: %d entries, %d skipped", err, len(r.Entries), r.Skipped)
	}
	// exactly at the limit is fine
	ok := append([]byte("#profile-title: x\n"), make([]byte, 0)...)
	ok = append(ok, []byte(hstunLine(t, "a.example.org:443", "", "a"))...)
	ok = append(ok, '\n')
	pad := MaxBody - len(ok)
	ok = append(ok, []byte(strings.Repeat("#", pad))...)
	if len(ok) != MaxBody {
		t.Fatal(len(ok))
	}
	if r, err := Parse(ok, nil); err != nil || len(r.Entries) != 1 {
		t.Fatalf("at the limit: %v", err)
	}
}

func TestFetch(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(strings.Join(xuiLines(t), "\n")))
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/sub/token":
			w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=4")
			w.Header().Set("Profile-Update-Interval", "24")
			fmt.Fprint(w, body)
		case "/redir":
			http.Redirect(w, r, "/sub/token", http.StatusFound)
		case "/ftp":
			http.Redirect(w, r, "ftp://example.com/x", http.StatusFound)
		case "/big":
			w.Write(make([]byte, MaxBody+10))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		default:
			http.Error(w, "nope", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	old := UserAgent
	UserAgent = "PTunnel/9.9"
	defer func() { UserAgent = old }()

	r, err := Fetch(context.Background(), srv.Client(), srv.URL+"/sub/token")
	if err != nil || len(r.Entries) != 8 || r.Interval != 24*time.Hour || r.Userinfo == nil || r.Userinfo.Total != 3 {
		t.Fatalf("%v %+v", err, r)
	}
	if gotUA != "PTunnel/9.9" {
		t.Fatalf("user agent %q", gotUA)
	}
	if r, err := Fetch(context.Background(), nil, srv.URL+"/redir"); err != nil || len(r.Entries) != 8 {
		t.Fatalf("redirect: %v", err)
	}
	for path, want := range map[string]string{"/ftp": "non-http", "/big": "larger", "/nope": "HTTP 403"} {
		if _, err := Fetch(context.Background(), nil, srv.URL+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v (want %q)", path, err, want)
		}
	}
	for _, bad := range []string{"ftp://example.com/x", "file:///etc/passwd", "example.com/sub", "", "http://"} {
		if _, err := Fetch(context.Background(), nil, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// the URL (it may hold a token) stays out of transport errors
	_, err = Fetch(context.Background(), nil, "http://127.0.0.1:1/secret-token")
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("error leaks the url: %v", err)
	}
	// the caller's context wins over the 15 s default
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Fetch(ctx, nil, srv.URL+"/slow"); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("slow: %v after %v", err, time.Since(start))
	}
}
