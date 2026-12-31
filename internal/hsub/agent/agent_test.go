package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const statusOut = `instance   cf   role exit   mode cloudflared   config /etc/hstun-cf   (adopted)
binary     hstun 0.11.0   /usr/local/bin/hstun
watch      ok (last ok 2026-12-30 11:20 UTC)
carriers   ws, http   public ?   forwards to 127.0.0.1:19980
hstun-cf-exit.service                    active
hstun-watch.timer                        active
`

const userListOut = `ID             NAME                 CREATED                EXPIRES                MBIT   STATE    USED/QUOTA             RESET    LAST SEEN
f318a84d3ae9   iran-phone1          2026-11-29T19:11:48Z   2026-12-29T19:11:48Z   0      expired  82.3 MB                -        2026-12-29 11:17
573096639705   hamid                2026-12-03T08:02:12Z   2027-12-03T08:02:12Z   0      active   34.6 MB                -        2026-12-29 11:18
b208cbdd5864   momo                 2026-12-30T11:15:15Z   2027-03-30T11:15:15Z   0      active   0 B / 200.00 GB (0%)   monthly  -
`

const usageJSON = `{"now":1798630245,"users":[{"id":"573096639705","name":"hamid","up":10,"down":20,"total":30,"quota":0,"period_start":1798629521,"sessions":1,"over_quota":false,"lifetime_up":10,"lifetime_down":20},
{"id":"b208cbdd5864","name":"momo","up":0,"down":0,"total":0,"quota":200000000000,"reset":"monthly","period_start":1798588800,"period_end":1801267200,"sessions":0,"over_quota":false,"lifetime_up":0,"lifetime_down":0},
{"id":"kbb","up":431958,"down":937340,"total":1369298,"quota":0,"sessions":1}]}`

const pathOut = `[hstun] no saved paths: these are the defaults derived from this install
ID         ADDRESS                            TLS     CARRIERS         EDGES                          LABEL
cf         bpd.example.org:443                system  chunk            104.16.0.1:443,104.21.43.22:443 CF
direct     203.0.113.7:24443                  spki    ws,http          -                              my direct
`

const linesJSON = `{"private":true,"user":"momo","exit":"Jery","lines":[{"name":"Jery · chunk CF","path":"cf","carrier":"chunk","server":"bpd.example.org:443","line":"hstun://SECRET#Jery"}]}`

type fakeRunner struct {
	mu    sync.Mutex
	calls []string
	fail  map[string]string // args prefix -> error text
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := strings.Join(args, " ")
	f.calls = append(f.calls, a)
	for p, msg := range f.fail {
		if strings.HasPrefix(strings.TrimPrefix(a, "--name cf "), p) {
			return nil, []byte("[hstun] " + msg + "\n"), errors.New("exit status 1")
		}
	}
	a = strings.TrimPrefix(a, "--name cf ")
	switch {
	case a == "status":
		return []byte(statusOut), nil, nil
	case a == "path list":
		return []byte(pathOut), nil, nil
	case a == "user list":
		return []byte(userListOut), nil, nil
	case a == "user usage --json":
		return []byte(usageJSON), nil, nil
	case strings.HasPrefix(a, "user lines"):
		return []byte(linesJSON), []byte("[hstun] warning: private\n"), nil
	case strings.HasPrefix(a, "user add"):
		return []byte("\nhstun-pair:SECRETSECRET\n"), []byte("[hstun] user added\n"), nil
	}
	return nil, nil, nil
}

func (f *fakeRunner) has(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.HasPrefix(strings.TrimPrefix(c, "--name cf "), prefix) {
			return true
		}
	}
	return false
}

func newEtc(t *testing.T) string {
	t.Helper()
	etc := t.TempDir()
	cf := filepath.Join(etc, "hstun-cf")
	must(t, os.MkdirAll(cf, 0o755))
	must(t, os.WriteFile(filepath.Join(cf, "install.conf"), []byte("ROLE=exit\nMODE=cloudflared\nDOMAIN='bpd.example.org'\nADOPTED=1\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(cf, "server.toml"), []byte(`[server]
role = "exit"
listen = "127.0.0.1:18444"
carriers = ["ws", "http"]
users_file = "/etc/hstun-cf/users.tsv"
usage_file = "/var/lib/hstun-cf/usage.json"
user_master_files = ["/etc/hstun-cf/user-master"]
admin_listen = "127.0.0.1:1"
[socks_exit]
udp = "dns"
`), 0o600))
	// an entry (client) instance and a stray directory are not inbounds
	entry := filepath.Join(etc, "hstun-entry1")
	must(t, os.MkdirAll(entry, 0o755))
	must(t, os.WriteFile(filepath.Join(entry, "install.conf"), []byte("ROLE=entry\n"), 0o600))
	must(t, os.MkdirAll(filepath.Join(etc, "hstun-nginx"), 0o755))
	return etc
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newCtl(t *testing.T, fr *fakeRunner) *Ctl {
	return &Ctl{Etc: newEtc(t), CtlBin: "hstun-ctl", Run: fr, HTTP: &http.Client{Timeout: time.Second}, CacheTTL: time.Hour}
}

func TestInboundsFound(t *testing.T) {
	c := newCtl(t, &fakeRunner{})
	in, err := c.Inbounds(context.Background())
	must(t, err)
	if len(in) != 1 {
		t.Fatalf("want 1 inbound (the entry is skipped), got %+v", in)
	}
	i := in[0]
	if i.ID != "cf" || i.Mode != "cloudflared" || i.Domain != "bpd.example.org" || i.Listen != "127.0.0.1:18444" {
		t.Errorf("wrong basics: %+v", i)
	}
	if i.Version != "0.11.0" || !i.Healthy || len(i.Units) != 2 || !i.PerUserKeys || !i.Counting || i.UDP != "dns" {
		t.Errorf("wrong status: %+v", i)
	}
	if i.Users != 2 { // hamid and momo are active; iran-phone1 is expired
		t.Errorf("active users = %d, want 2", i.Users)
	}
	if len(i.Paths) != 2 || i.Paths[0].ID != "cf" || len(i.Paths[0].Edges) != 2 || i.Paths[1].Label != "my direct" || i.Paths[1].Edges != nil {
		t.Errorf("wrong paths: %+v", i.Paths)
	}
}

func TestDefaultInstanceHasNoNameFlag(t *testing.T) {
	fr := &fakeRunner{}
	etc := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(etc, "hstun"), 0o755))
	must(t, os.WriteFile(filepath.Join(etc, "hstun", "install.conf"), []byte("ROLE=exit\nMODE=nginx\n"), 0o600))
	c := &Ctl{Etc: etc, CtlBin: "hstun-ctl", Run: fr, CacheTTL: time.Hour}
	in, err := c.Inbounds(context.Background())
	must(t, err)
	if len(in) != 1 || in[0].ID != "default" {
		t.Fatalf("got %+v", in)
	}
	for _, call := range fr.calls {
		if strings.Contains(call, "--name") {
			t.Errorf("the default instance must not get --name: %q", call)
		}
	}
}

func TestUsersMerged(t *testing.T) {
	c := newCtl(t, &fakeRunner{})
	us, err := c.Users(context.Background(), "cf")
	must(t, err)
	if len(us) != 3 {
		t.Fatalf("got %d users: %+v", len(us), us)
	}
	m := map[string]User{}
	for _, u := range us {
		m[u.Name] = u
	}
	if m["iran-phone1"].State != "expired" || m["hamid"].Up != 10 || m["hamid"].Down != 20 || m["hamid"].Sessions != 1 {
		t.Errorf("hamid/iran-phone1 wrong: %+v %+v", m["hamid"], m["iran-phone1"])
	}
	if m["momo"].Quota != 200000000000 || m["momo"].Reset != "monthly" || m["momo"].PeriodEnd != 1801267200 {
		t.Errorf("momo wrong: %+v", m["momo"])
	}
}

func TestAddUserArgsAndHiddenKey(t *testing.T) {
	fr := &fakeRunner{}
	c := newCtl(t, fr)
	u, err := c.AddUser(context.Background(), "cf", NewUser{Name: "ali", Expires: "90d", Mbit: 20, Quota: 5_000_000_000, Reset: "monthly"})
	// the fake list has no ali, so the lookup afterwards fails: the call still went out
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, user %+v", err, u)
	}
	want := "user add ali --expires 90d --mbit 20 --quota 5000000000 --reset monthly"
	if !fr.has(want) {
		t.Errorf("expected call %q, got %v", want, fr.calls)
	}
}

func TestAddExistingUserOnlySetsLimits(t *testing.T) {
	fr := &fakeRunner{}
	c := newCtl(t, fr)
	u, err := c.AddUser(context.Background(), "cf", NewUser{Name: "momo", Quota: 100_000_000_000, Reset: "monthly", Expires: "never"})
	must(t, err)
	if u.Name != "momo" {
		t.Errorf("got %+v", u)
	}
	if fr.has("user add") {
		t.Error("an active user must not be added again")
	}
	if !fr.has("user set momo --quota 100000000000 --reset monthly --expires never") {
		t.Errorf("calls: %v", fr.calls)
	}
}

func TestPatchAndRevoke(t *testing.T) {
	fr := &fakeRunner{}
	c := newCtl(t, fr)
	q := int64(0)
	r := "none"
	_, err := c.PatchUser(context.Background(), "cf", "momo", UserPatch{Quota: &q, Reset: &r, ResetUsage: true})
	must(t, err)
	if !fr.has("user set momo --quota none --reset none") || !fr.has("user reset-usage momo") {
		t.Errorf("calls: %v", fr.calls)
	}
	// a changed limit on an expired user is refused
	_, err = c.PatchUser(context.Background(), "cf", "iran-phone1", UserPatch{Quota: &q})
	var br *BadRequestError
	if !errors.As(err, &br) {
		t.Errorf("want a bad request for an expired user, got %v", err)
	}
	must(t, c.RevokeUser(context.Background(), "cf", "hamid"))
	if !fr.has("user revoke hamid") {
		t.Errorf("calls: %v", fr.calls)
	}
	// revoking twice is fine
	fr2 := &fakeRunner{}
	c2 := newCtl(t, fr2)
	must(t, c2.RevokeUser(context.Background(), "cf", "hamid"))
}

func TestValidation(t *testing.T) {
	c := newCtl(t, &fakeRunner{})
	ctx := context.Background()
	var br *BadRequestError
	cases := []NewUser{
		{Name: "bad name"}, {Name: "x;rm -rf"}, {Name: ""}, {Name: "a", Expires: "tomorrow"}, {Name: "a", Reset: "yearly"},
		{Name: "a", Quota: -1}, {Name: "a", Mbit: -2}, {Name: "../x"},
		// words hstun-ctl reads as commands or flags
		{Name: "version"}, {Name: "restart"}, {Name: "-foo"}, {Name: "--help"}, {Name: ".x"},
	}
	for _, n := range cases {
		if _, err := c.AddUser(ctx, "cf", n); !errors.As(err, &br) {
			t.Errorf("%+v: want a bad request, got %v", n, err)
		}
	}
	if _, err := c.AddUser(ctx, "nope", NewUser{Name: "a"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown inbound: %v", err)
	}
	if _, err := c.Users(ctx, "../etc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("traversal: %v", err)
	}
	for _, n := range []string{"version", "-x", "restart"} {
		if err := c.RevokeUser(ctx, "cf", n); !errors.Is(err, ErrNotFound) {
			t.Errorf("revoke %q: %v", n, err)
		}
		if _, err := c.PatchUser(ctx, "cf", n, UserPatch{}); !errors.Is(err, ErrNotFound) {
			t.Errorf("patch %q: %v", n, err)
		}
		if _, err := c.UserLines(ctx, "cf", n, nil, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("lines %q: %v", n, err)
		}
	}
	if _, err := c.AddPath(ctx, "cf", NewPath{ID: "BAD", Address: "a:1"}); !errors.As(err, &br) {
		t.Errorf("path id: %v", err)
	}
	if _, err := c.AddPath(ctx, "cf", NewPath{ID: "ok", Address: "no-port"}); !errors.As(err, &br) {
		t.Errorf("path address: %v", err)
	}
	if _, err := c.AddPath(ctx, "cf", NewPath{ID: "ok", Address: "a:1", Carriers: []string{"quic"}}); !errors.As(err, &br) {
		t.Errorf("path carrier: %v", err)
	}
	if _, err := c.UserLines(ctx, "cf", "momo", []string{"a b"}, ""); !errors.As(err, &br) {
		t.Errorf("lines path: %v", err)
	}
}

func TestPathsOps(t *testing.T) {
	fr := &fakeRunner{}
	c := newCtl(t, fr)
	_, err := c.AddPath(context.Background(), "cf", NewPath{ID: "cf2", Address: "x.example.org:443", Carriers: []string{"chunk", "ws"}, Edges: []string{"104.16.0.1:443"}, TLS: "system", Label: "CF two"})
	must(t, err)
	if !fr.has("path add cf2 x.example.org:443 --carriers chunk,ws --connect 104.16.0.1:443 --tls system --label CF two") {
		t.Errorf("calls: %v", fr.calls)
	}
	_, err = c.RemovePath(context.Background(), "cf", "cf2")
	must(t, err)
	if !fr.has("path remove cf2") {
		t.Errorf("calls: %v", fr.calls)
	}
}

func TestToolErrorsAreShortAndHideKeys(t *testing.T) {
	fr := &fakeRunner{fail: map[string]string{"user revoke": "no active user named x", "user lines": "leak hstun://SECRET here"}}
	c := newCtl(t, fr)
	err := c.RevokeUser(context.Background(), "cf", "hamid")
	if err == nil || !strings.Contains(err.Error(), "no active user named x") {
		t.Errorf("got %v", err)
	}
	_, err = c.UserLines(context.Background(), "cf", "momo", nil, "")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("a key must never reach an error: %v", err)
	}
}

func TestSessionsFromAdminStats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"sessions":[{"id":1,"name":"momo","carrier":"http","ip":"198.51.100.4","since":"2026-12-30T11:18:38Z","streams":3}]}`)
	}))
	defer srv.Close()
	c := newCtl(t, &fakeRunner{})
	s, err := c.sessionsAt(context.Background(), strings.TrimPrefix(srv.URL, "http://"))
	must(t, err)
	if len(s) != 1 || s[0].Name != "momo" || s[0].Streams != 3 {
		t.Errorf("got %+v", s)
	}
}

func TestParseStatusAndPaths(t *testing.T) {
	v, u := parseStatus(statusOut)
	if v != "0.11.0" || len(u) != 2 || u[0].Name != "hstun-cf-exit.service" || u[0].State != "active" {
		t.Errorf("status: %q %+v", v, u)
	}
	if got := parsePaths(""); got != nil {
		t.Errorf("empty: %+v", got)
	}
}

// path list: the table before and after the ECH column was added; a label with spaces stays whole.
func TestParsePathsWithAndWithoutECH(t *testing.T) {
	old := "ID         ADDRESS                            TLS     CARRIERS         EDGES                          LABEL\n" +
		"direct     203.0.113.5:443                    spki    ws,http          -                              direct\n" +
		"cf         cf.example.org:443                 system  chunk            104.16.0.1:443                 CF main\n"
	got := parsePaths(old)
	if len(got) != 2 || got[1].Label != "CF main" || got[1].ECH != "" || got[1].Edges[0] != "104.16.0.1:443" {
		t.Fatalf("old table: %+v", got)
	}
	cur := "ID         ADDRESS                            TLS     CARRIERS         EDGES                          LABEL          ECH\n" +
		"direct     203.0.113.5:443                    spki    ws,http          -                              direct         -\n" +
		"cf         cf.example.org:443                 system  chunk            104.16.0.1:443                 CF main        cloudflare\n" +
		"cf2        cf2.example.org:443                system  chunk            -                              CF two         custom\n"
	got = parsePaths(cur)
	if len(got) != 3 || got[0].ECH != "" || got[0].Label != "direct" || got[1].ECH != "cloudflare" || got[1].Label != "CF main" || got[2].ECH != "custom" || got[2].Label != "CF two" {
		t.Fatalf("table with the ECH column: %+v", got)
	}
}

// ---- HTTP, auth, join string ----

func testAPI(t *testing.T) (*httptest.Server, *fakeRunner) {
	fr := &fakeRunner{}
	c := newCtl(t, fr)
	a, err := NewAPI(c, slog.New(slog.NewTextHandler(io.Discard, nil)), "tok-0123456789abcdef0123456789abcdef", nil)
	must(t, err)
	return httptest.NewServer(a.Handler()), fr
}

func do(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const goodTok = "tok-0123456789abcdef0123456789abcdef"

func TestAPIAuthAndRoutes(t *testing.T) {
	srv, _ := testAPI(t)
	defer srv.Close()
	for _, tok := range []string{"", "wrong", goodTok + "x"} {
		code, body := do(t, "GET", srv.URL+"/v1/inbounds", tok, "")
		if code != 404 || !strings.Contains(body, "404") {
			t.Errorf("token %q: %d %q (every wrong request gets the plain 404)", tok, code, body)
		}
	}
	code, body := do(t, "GET", srv.URL+"/v1/inbounds", goodTok, "")
	if code != 200 || !strings.Contains(body, `"id":"cf"`) {
		t.Fatalf("inbounds: %d %s", code, body)
	}
	code, body = do(t, "GET", srv.URL+"/v1/inbounds/cf/users", goodTok, "")
	if code != 200 || !strings.Contains(body, `"momo"`) {
		t.Fatalf("users: %d %s", code, body)
	}
	code, body = do(t, "GET", srv.URL+"/v1/inbounds/cf/users/momo/lines?path=cf&label=Jery", goodTok, "")
	if code != 200 || !strings.Contains(body, `"private":true`) {
		t.Fatalf("lines: %d %s", code, body)
	}
	code, _ = do(t, "GET", srv.URL+"/v1/inbounds/nope/users", goodTok, "")
	if code != 404 {
		t.Errorf("unknown inbound: %d", code)
	}
	code, body = do(t, "POST", srv.URL+"/v1/inbounds/cf/users", goodTok, `{"name":"bad name"}`)
	if code != 400 {
		t.Errorf("bad name: %d %s", code, body)
	}
	code, _ = do(t, "POST", srv.URL+"/v1/inbounds/cf/users", goodTok, `{"name":"ali","surprise":1}`)
	if code != 400 {
		t.Errorf("unknown JSON field must be refused: %d", code)
	}
	code, _ = do(t, "GET", srv.URL+"/v1/nothing", goodTok, "")
	if code != 404 {
		t.Errorf("unknown route: %d", code)
	}
}

func TestAPIBlocksAfterFailures(t *testing.T) {
	srv, _ := testAPI(t)
	defer srv.Close()
	for i := 0; i < 12; i++ {
		do(t, "GET", srv.URL+"/v1/info", "wrong", "")
	}
	// the right token from the same address is now refused too, until the window passes
	code, _ := do(t, "GET", srv.URL+"/v1/info", goodTok, "")
	if code != 404 {
		t.Errorf("after 10 failures from one address the answer is the decoy 404, got %d", code)
	}
}

func TestAPIAllowList(t *testing.T) {
	fr := &fakeRunner{}
	a, err := NewAPI(newCtl(t, fr), slog.New(slog.NewTextHandler(io.Discard, nil)), goodTok, []string{"203.0.113.0/24"})
	must(t, err)
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	code, _ := do(t, "GET", srv.URL+"/v1/info", goodTok, "")
	if code != 404 {
		t.Errorf("127.0.0.1 is not in the allow list, got %d", code)
	}
}

func TestInitJoinAndServeTLSPin(t *testing.T) {
	dir := t.TempDir()
	join, err := Init(InitOptions{Dir: dir, Listen: "127.0.0.1:0", Advertise: "127.0.0.1:8443"})
	must(t, err)
	if _, err := Init(InitOptions{Dir: dir, Listen: "127.0.0.1:0"}); err == nil {
		t.Error("init must refuse to overwrite")
	}
	for _, f := range []string{"token", "key.pem", "cert.pem", "agent.toml"} {
		st, err := os.Stat(filepath.Join(dir, f))
		must(t, err)
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, want 0600", f, st.Mode().Perm())
		}
	}
	j, err := ParseJoin(join)
	must(t, err)
	if j.Addr != "127.0.0.1:8443" || len(j.Token) != 64 || j.SPKI == "" {
		t.Errorf("join: %+v", j)
	}
	if j2, err := ShowJoin(filepath.Join(dir, "agent.toml")); err != nil || j2 != join {
		t.Errorf("show-join must print the same string: %v", err)
	}
	// serve on a free port and connect with the pin
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	cfgPath := filepath.Join(dir, "agent.toml")
	must(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("listen = %q\nadvertise = %q\netc_dir = %q\n", addr, addr, newEtc(t))), 0o600))
	join, err = ShowJoin(cfgPath)
	must(t, err)
	j, _ = ParseJoin(join)
	cfg, err := LoadConfig(cfgPath)
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() { cancel(); <-done }()
	var resp *http.Response
	for i := 0; i < 50; i++ {
		req, _ := http.NewRequest("GET", "https://"+addr+"/v1/info", nil)
		req.Header.Set("Authorization", "Bearer "+j.Token)
		resp, err = PinnedClient(j.SPKI, 5*time.Second).Do(req)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	must(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var info map[string]any
	must(t, json.Unmarshal(b, &info))
	if resp.StatusCode != 200 || info["agent"] == nil {
		t.Fatalf("info: %d %s", resp.StatusCode, b)
	}
	// a wrong pin must fail
	if _, err := PinnedClient("AAAA", 5*time.Second).Get("https://" + addr + "/v1/info"); err == nil {
		t.Error("a wrong pin must be refused")
	}
}

func TestParseJoinErrors(t *testing.T) {
	for _, s := range []string{"", "hstun://x", "hsub-node:!!!", "hsub-node:" + "e30"} {
		if _, err := ParseJoin(s); err == nil {
			t.Errorf("%q must be refused", s)
		}
	}
}

func TestTokenFileMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	must(t, os.WriteFile(p, []byte(strings.Repeat("a", 64)+"\n"), 0o644))
	if _, err := ReadToken(p); err == nil {
		t.Error("a world-readable token file must be refused")
	}
	must(t, os.Chmod(p, 0o600))
	if _, err := ReadToken(p); err != nil {
		t.Error(err)
	}
}
