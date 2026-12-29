package sub

import (
	"context"
	"encoding/base64"
	"errors"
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

// foreignLines are what other panels list: PTunnel refuses a subscription that has any of them.
func foreignLines() []string {
	return []string{
		"vless://" + uuid1 + "@cdn.example.com:443?type=ws&security=tls&path=%2Fws&sni=cdn.example.com#Berlin-user1",
		"trojan://pa55word@tj.example.com:443?security=tls#Trojan%20One",
		vmessLink("Vmess One"),
		"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:sspass")) + "@ss.example.com:8388#SS%20One",
		"hysteria2://hy-pass@hy.example.com:443/?sni=hy.example.com#Hy2",
		"tuic://" + uuid1 + ":tpass@tu.example.com:443?congestion_control=bbr#Tuic",
	}
}

// hstunLines are three paths to one server and one other server, as the hsub server lists them.
func hstunLines(t testing.TB) []string {
	t.Helper()
	path := func(server, carrier, connect, name string) string {
		c := &pair.Code{Server: server, Carrier: carrier, TLS: "system", Secret: secret, User: user1, Connect: connect}
		l, err := pair.Line(c.String(), name)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	other := &pair.Code{Server: "other.example.org:443", Carrier: "ws", TLS: "system", Secret: strings.Repeat("ab", 32)}
	ol, err := pair.Line(other.String(), "Other")
	if err != nil {
		t.Fatal(err)
	}
	return []string{
		path("ex.example.org:443", "ws", "", "Paris ws"),
		path("ex.example.org:443", "http", "", "Paris http"),
		path("cf.example.org:443", "chunk", "104.16.1.1:443,104.16.2.2:443", "Paris پاریس"),
		ol,
	}
}

func TestParseForms(t *testing.T) {
	lines := hstunLines(t)
	pairCode := &pair.Code{Server: "pc.example.org:443", Carrier: "ws", TLS: "system", Secret: secret}
	lines = append(lines, pairCode.String()) // a bare pair code is an entry too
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
			if len(r.Entries) != len(lines) || r.Skipped != 0 || r.Foreign != 0 {
				t.Fatalf("entries %d skipped %d foreign %d", len(r.Entries), r.Skipped, r.Foreign)
			}
			id := keyID(t)
			want := []struct{ name, key string }{
				{"Paris ws", "hstun:ex.example.org:443|ws|" + id},
				{"Paris http", "hstun:ex.example.org:443|http|" + id},
				{"Paris پاریس", "hstun:cf.example.org:443|chunk|" + id + "|104.16.1.1:443,104.16.2.2:443"},
				{"Other", "hstun:other.example.org:443|ws|-"},
				{"", "hstun:pc.example.org:443|ws|-"},
			}
			for i, w := range want {
				e := r.Entries[i]
				if e.Kind != "hstun" || e.Name != w.name || e.Key != w.key {
					t.Errorf("entry %d: %+v want %+v", i, e, w)
				}
				if e.Raw != lines[i] {
					t.Errorf("entry %d raw %q", i, e.Raw)
				}
			}
			// the three paths of one user and exit share a group, the others do not
			g := r.Entries[0].Group
			if g == "" || r.Entries[1].Group != g || r.Entries[2].Group != g || r.Entries[3].Group == g || r.Entries[4].Group == g || r.Entries[3].Group == r.Entries[4].Group {
				t.Errorf("groups: %q %q %q %q %q", g, r.Entries[1].Group, r.Entries[2].Group, r.Entries[3].Group, r.Entries[4].Group)
			}
		})
	}
}

// Any foreign entry refuses the subscription with a *ForeignError, whatever the form, but the hstun entries are still read.
func TestForeignEntriesRefuse(t *testing.T) {
	hl := hstunLines(t)
	for _, fl := range foreignLines() {
		body := strings.Join(append([]string{hl[0], fl}, hl[1:]...), "\n")
		for name, b := range map[string]string{"plain": body, "base64": base64.StdEncoding.EncodeToString([]byte(body))} {
			r, err := Parse([]byte(b), nil)
			var fe *ForeignError
			if !errors.As(err, &fe) || !errors.Is(err, ErrForeign) || fe.Count != 1 {
				t.Fatalf("%s %.20s: %v", name, fl, err)
			}
			if len(r.Entries) != len(hl) || r.Foreign != 1 {
				t.Fatalf("%s: %d entries, %d foreign", name, len(r.Entries), r.Foreign)
			}
		}
	}
	// only foreign lines: still the foreign error, not "no servers"
	_, err := Parse([]byte(strings.Join(foreignLines(), "\n")), nil)
	var fe *ForeignError
	if !errors.As(err, &fe) || fe.Count != 6 || len(fe.Schemes) != 6 || fe.Schemes[0] != "hysteria2" {
		t.Fatalf("%v", err)
	}
	if errors.Is(err, ErrNoEntries) {
		t.Fatal("foreign is not 'no entries'")
	}
	// a JSON Xray config (one object, or the 3x-ui array) is foreign too
	for _, js := range []string{xuiJSON, `{"remarks":"One","outbounds":[{"protocol":"vless"}]}`} {
		if _, err := Parse([]byte(js), nil); !errors.Is(err, ErrForeign) {
			t.Fatalf("json: %v", err)
		}
	}
	if _, err := Parse([]byte(base64.StdEncoding.EncodeToString([]byte(xuiJSON))), nil); !errors.Is(err, ErrForeign) {
		t.Fatalf("base64 json: %v", err)
	}
	// JSON that is no Xray config is just unusable
	if _, err := Parse([]byte(`[{"a":1}]`), nil); !errors.Is(err, ErrNoEntries) {
		t.Fatalf("%v", err)
	}
}

func keyID(t testing.TB) string {
	c, err := pair.Parse(hstunLine(t, "ex.example.org:443", user1, ""))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(hstunKey(c), "hstun:ex.example.org:443|chunk|")
}

func TestGroupIDIgnoresPathAndName(t *testing.T) {
	a, _ := pair.Parse(hstunLine(t, "a.example.org:443", user1, "x"))
	b, _ := pair.Parse(hstunLine(t, "b.example.org:443", user1, "y"))
	b.Carrier, b.Connect = "ws", "1.2.3.4:443"
	n, _ := pair.Parse(hstunLine(t, "a.example.org:443", "", "x"))
	if a.GroupID() == "" || a.GroupID() != b.GroupID() || a.GroupID() == n.GroupID() || strings.Contains(a.GroupID(), secret[:8]) {
		t.Fatalf("%q %q %q", a.GroupID(), b.GroupID(), n.GroupID())
	}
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
	r, err := Parse([]byte(strings.Join(hstunLines(t), "\n")), h)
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

func TestSkippedAndDuplicates(t *testing.T) {
	good := hstunLine(t, "a.example.org:443", "", "a")
	body := strings.Join([]string{
		good, good, // duplicate key
		"hstun://AAAA#broken",
		"hstun://" + strings.Repeat("A", 10),
		"hstun-pair:AAAA",
		"https://example.com/info",
		"just words",
		`<a href="https://example.com/login">Login</a>`,
		hstunLine(t, "b.example.org:443", "", "b"),
	}, "\n")
	r, err := Parse([]byte(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Entries) != 2 || r.Skipped != 7 || r.Foreign != 0 {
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
		"bare scheme":  "https://example.com/not-a-proxy",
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
	var b strings.Builder
	for i := 0; i < MaxEntries+50; i++ {
		fmt.Fprintf(&b, "%s\n", hstunLine(t, fmt.Sprintf("h%d.example.org:443", i), "", "n"))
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

// The app's language travels in the URL fragment and leaves as Accept-Language; a fragment that is not ours is left alone.
func TestFetchSendsTheAppLanguage(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(strings.Join(hstunLines(t), "\n")))
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Accept-Language")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()
	for fragment, want := range map[string]string{
		"#ptunnel-lang=fa":       "fa",
		"#ptunnel-lang=zh-CN":    "zh-CN",
		"#ptunnel-lang=bad lang": "",
		"#ptunnel-lang=":         "",
		"#something":             "",
		"":                       "",
	} {
		got = "unset"
		if _, err := Fetch(context.Background(), srv.Client(), srv.URL+"/sub/token"+fragment); err != nil {
			t.Fatalf("%q: %v", fragment, err)
		}
		if got != want {
			t.Errorf("%q: Accept-Language %q, want %q", fragment, got, want)
		}
	}
}

func TestFetch(t *testing.T) {
	body := base64.StdEncoding.EncodeToString([]byte(strings.Join(hstunLines(t), "\n")))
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
	if err != nil || len(r.Entries) != 4 || r.Interval != 24*time.Hour || r.Userinfo == nil || r.Userinfo.Total != 3 {
		t.Fatalf("%v %+v", err, r)
	}
	if gotUA != "PTunnel/9.9" {
		t.Fatalf("user agent %q", gotUA)
	}
	if r, err := Fetch(context.Background(), nil, srv.URL+"/redir"); err != nil || len(r.Entries) != 4 {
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

func TestReportHeader(t *testing.T) {
	line := hstunLine(t, "a.example.org:443", "", "x")
	for v, want := range map[string]bool{"1": true, " 1 ": true, "0": false, "": false, "yes": false} {
		h := http.Header{}
		if v != "" {
			h.Set("PTunnel-Report", v)
		}
		r, err := Parse([]byte(line), h)
		if err != nil || r.Report != want {
			t.Errorf("%q: %v %v", v, err, r.Report)
		}
	}
	// a "#PTunnel-Report: 1" comment in the body counts too, like the other metadata
	r, _ := Parse([]byte("#PTunnel-Report: 1\n"+line), nil)
	if !r.Report {
		t.Error("body comment ignored")
	}
}

func TestMirrorsHeader(t *testing.T) {
	line := hstunLine(t, "a.example.org:443", "", "x")
	long := "https://m.example/" + strings.Repeat("a", MaxMirrorLen)
	cases := []struct {
		name string
		vals []string
		want []string
	}{
		{"none", nil, nil},
		{"two", []string{"https://a.example/sub/1, https://b.example:8443/s/2"}, []string{"https://a.example/sub/1", "https://b.example:8443/s/2"}},
		{"two header lines", []string{"https://a.example/1", "https://b.example/2"}, []string{"https://a.example/1", "https://b.example/2"}},
		{"http, relative, other schemes and junk dropped", []string{"http://a.example/1, /relative, ftp://a.example/x, javascript:alert(1), , not a url, https://ok.example/1"}, []string{"https://ok.example/1"}},
		{"no host", []string{"https:///x, https://:443/x"}, nil},
		{"user info dropped", []string{"https://user:pw@a.example/x, https://b.example/y"}, []string{"https://b.example/y"}},
		{"duplicates", []string{"https://a.example/1, https://a.example/1"}, []string{"https://a.example/1"}},
		{"too long", []string{long + ", https://ok.example/1"}, []string{"https://ok.example/1"}},
		{"capped", []string{"https://1.example/, https://2.example/, https://3.example/, https://4.example/, https://5.example/, https://6.example/, https://7.example/"},
			[]string{"https://1.example/", "https://2.example/", "https://3.example/", "https://4.example/", "https://5.example/"}},
	}
	for _, c := range cases {
		h := http.Header{}
		for _, v := range c.vals {
			h.Add("PTunnel-Mirrors", v)
		}
		r, err := Parse([]byte(line), h)
		if err != nil {
			t.Fatal(c.name, err)
		}
		if strings.Join(r.Mirrors, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: got %q want %q", c.name, r.Mirrors, c.want)
		}
	}
	// a "#PTunnel-Mirrors:" comment in the body counts when the header is missing
	r, _ := Parse([]byte("#PTunnel-Mirrors: https://a.example/1\n"+line), nil)
	if len(r.Mirrors) != 1 {
		t.Errorf("body comment ignored: %q", r.Mirrors)
	}
}
