package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/users"
)

type fakeNode struct {
	panel.NodeAPI
	paths []agent.Path
}

func (f *fakeNode) Info(context.Context) (panel.Info, error) {
	return panel.Info{Agent: "0.3.0", Host: "jery"}, nil
}
func (f *fakeNode) Inbounds(context.Context) ([]agent.Inbound, error) {
	return []agent.Inbound{{ID: "cf", Role: "exit", Mode: "cloudflared", Healthy: true, Users: 2, Paths: f.paths}, {ID: "app", Mode: "direct", Healthy: true}}, nil
}
func (f *fakeNode) Users(context.Context, string) ([]agent.User, error) { return nil, nil }
func (f *fakeNode) AddUser(context.Context, string, agent.NewUser) (agent.User, error) {
	return agent.User{ID: "aabbccddeeff", State: "active"}, nil
}
func (f *fakeNode) PatchUser(context.Context, string, string, agent.UserPatch) (agent.User, error) {
	return agent.User{}, nil
}
func (f *fakeNode) Revoke(context.Context, string, string) error { return nil }
func (f *fakeNode) Lines(context.Context, string, string, []string, string) (agent.Lines, error) {
	return agent.Lines{}, nil
}
func (f *fakeNode) Sessions(context.Context, string) ([]agent.Session, error) {
	return []agent.Session{{Name: "ali", Carrier: "http", IP: "198.51.100.4", Since: "2026-12-30T11:00:00Z", Streams: 2}}, nil
}
func (f *fakeNode) AddPath(_ context.Context, _ string, p agent.NewPath) ([]agent.Path, error) {
	f.paths = append(f.paths, agent.Path{ID: p.ID, Address: p.Address, TLS: "system", Carriers: p.Carriers})
	return f.paths, nil
}
func (f *fakeNode) RemovePath(_ context.Context, _ string, id string) ([]agent.Path, error) {
	var keep []agent.Path
	for _, p := range f.paths {
		if p.ID != id {
			keep = append(keep, p)
		}
	}
	f.paths = keep
	return keep, nil
}

func init() { pbkdf2Iterations, minIterations = 1000, 100 }

const base = "panelpath1"
const adminPass = "correct horse battery"

type env struct {
	t      *testing.T
	w      *Web
	ts     *httptest.Server
	cfg    *config.Config
	cl     *http.Client
	csrf   string
	node   *fakeNode
	rec    *panel.Reconciler
	reload int
	now    time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{t: t, node: &fakeNode{}, now: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)}
	cfg := config.Defaults()
	cfg.BasePath = "subpath123"
	cfg.UsersFile = filepath.Join(dir, "users.json")
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.SettingsFile = filepath.Join(dir, "settings.json")
	cfg.PublicBase = "https://sub.example.org"
	cfg.Panel = config.Panel{Enabled: true, Listen: "127.0.0.1:0", BasePath: base, AuthFile: filepath.Join(dir, "auth.json"), SessionHours: 1}
	e.cfg = &cfg
	a, err := NewAuth("admin", adminPass, e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAuth(cfg.Panel.AuthFile, a); err != nil {
		t.Fatal(err)
	}
	f := &users.File{Nodes: []users.Node{{Name: "Jery", Addr: "j.example:1", Token: "tok", SPKI: "pin", Enabled: true, Added: e.now}}}
	if err := users.Write(cfg.UsersFile, f); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.rec = panel.New(cfg.UsersFile, log)
	e.rec.Now = func() time.Time { return e.now }
	e.rec.NewNode = func(users.Node) panel.NodeAPI { return e.node }
	w, err := New(Options{Cfg: &cfg, Settings: func() *config.Config { o, _ := config.ReadOverlay(cfg.SettingsFile); c, _ := o.Apply(&cfg); return c },
		OnSettings: func() error { e.reload++; return nil }, Rec: e.rec, Log: log, Version: "9.9.9", Now: func() time.Time { return e.now },
		Sleep: func(time.Duration) {}, Node: func(users.Node) panel.NodeAPI { return e.node }})
	if err != nil {
		t.Fatal(err)
	}
	e.w = w
	e.ts = httptest.NewServer(w.Handler())
	t.Cleanup(e.ts.Close)
	jar, _ := cookiejar.New(nil)
	e.cl = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return e
}

func (e *env) tick() {
	e.t.Helper()
	if err := e.rec.Tick(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) do(method, path string, body any) (int, map[string]any, string) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		if s, ok := body.(string); ok {
			rd = strings.NewReader(s)
		} else {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
	}
	req, _ := http.NewRequest(method, e.ts.URL+"/"+base+"/api/"+path, rd)
	if e.csrf != "" {
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	resp, err := e.cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m, string(raw)
}

func (e *env) login() {
	e.t.Helper()
	code, m, raw := e.do("POST", "login", map[string]string{"user": "admin", "password": adminPass})
	if code != 200 {
		e.t.Fatalf("login: %d %s", code, raw)
	}
	e.csrf, _ = m["csrf"].(string)
}

func (e *env) users() []any {
	e.t.Helper()
	code, m, raw := e.do("GET", "users", nil)
	if code != 200 {
		e.t.Fatalf("users: %d %s", code, raw)
	}
	return m["users"].([]any)
}

func TestLoginSessionAndCSRF(t *testing.T) {
	e := newEnv(t)
	if code, _, _ := e.do("GET", "users", nil); code != 401 {
		t.Fatalf("no session: %d", code)
	}
	if code, _, _ := e.do("POST", "login", map[string]string{"user": "admin", "password": "wrong password!"}); code != 401 {
		t.Fatalf("wrong password: %d", code)
	}
	if code, _, _ := e.do("POST", "login", map[string]string{"user": "nobody", "password": adminPass}); code != 401 {
		t.Fatalf("wrong user: %d", code)
	}
	e.login()
	if code, m, _ := e.do("GET", "me", nil); code != 200 || m["user"] != "admin" || m["version"] != "9.9.9" {
		t.Fatalf("me: %d %v", code, m)
	}
	// every change needs the CSRF token
	good := e.csrf
	e.csrf = ""
	if code, _, _ := e.do("POST", "users", map[string]string{"name": "x"}); code != 403 {
		t.Errorf("a change without the CSRF token: %d", code)
	}
	e.csrf = "wrong"
	if code, _, _ := e.do("POST", "users", map[string]string{"name": "x"}); code != 403 {
		t.Errorf("a change with a wrong CSRF token: %d", code)
	}
	e.csrf = good
	if code, _, _ := e.do("POST", "users", map[string]string{"name": "x"}); code != 200 {
		t.Errorf("a change with the right token: %d", code)
	}
	// the cookie is HttpOnly and SameSite=Strict, scoped to the panel path
	resp, _ := http.Post(e.ts.URL+"/"+base+"/api/login", "application/json", strings.NewReader(`{"user":"admin","password":"`+adminPass+`"}`))
	c := resp.Cookies()
	resp.Body.Close()
	if len(c) != 1 || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode || c[0].Path != "/"+base+"/" {
		t.Errorf("cookie: %+v", c)
	}
	// logout ends the session
	e.do("POST", "logout", nil)
	if code, _, _ := e.do("GET", "users", nil); code != 401 {
		t.Errorf("after logout: %d", code)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 5; i++ {
		e.do("POST", "login", map[string]string{"user": "admin", "password": "wrong password!"})
	}
	code, _, _ := e.do("POST", "login", map[string]string{"user": "admin", "password": adminPass})
	if code != 429 {
		t.Errorf("the sixth attempt in a minute: %d", code)
	}
	e.now = e.now.Add(2 * time.Minute)
	if code, _, _ := e.do("POST", "login", map[string]string{"user": "admin", "password": adminPass}); code != 200 {
		t.Errorf("after a minute: %d", code)
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.now = e.now.Add(30 * time.Minute)
	if code, _, _ := e.do("GET", "users", nil); code != 200 {
		t.Fatalf("within the idle time: %d", code)
	}
	e.now = e.now.Add(90 * time.Minute)
	if code, _, _ := e.do("GET", "users", nil); code != 401 {
		t.Fatalf("after the idle time: %d", code)
	}
}

func TestEverythingOutsideThePrefixIsTheDecoy(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/", "/login", "/api/users", "/" + base + "x/", "/other/api/me", "/" + base + "/nothing", "/" + base + "/api"} {
		resp, err := http.Get(e.ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 404 || !strings.Contains(string(b), "Not Found") {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	resp, _ := e.cl.Get(e.ts.URL + "/" + base)
	if resp.StatusCode != 302 || resp.Header.Get("Location") != "/"+base+"/" {
		t.Errorf("the prefix without a slash: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	for _, p := range []string{"/", "/app.js", "/style.css"} {
		resp, err := http.Get(e.ts.URL + "/" + base + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(b) == 0 {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") || resp.Header.Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: headers %v", p, resp.Header)
		}
	}
}

func TestPageHasNoInlineScriptOrStyle(t *testing.T) {
	b, err := assets.ReadFile("assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "<style") || strings.Contains(s, " style=") || strings.Contains(s, "onclick=") || strings.Count(s, "<script") != 1 || !strings.Contains(s, `<script src="app.js">`) {
		t.Errorf("the content security policy forbids inline code:\n%s", s)
	}
	js, _ := assets.ReadFile("assets/app.js")
	if strings.Contains(string(js), "innerHTML") || strings.Contains(string(js), "eval(") || strings.Contains(string(js), "document.write") {
		t.Error("the page script must add server text as text, never as HTML")
	}
}

func TestUserLifecycle(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code, _, raw := e.do("POST", "users", map[string]any{"name": "bad name"}); code != 400 {
		t.Fatalf("bad name: %d %s", code, raw)
	}
	for _, n := range []string{"version", "restart", "-x", ".x"} {
		if code, _, raw := e.do("POST", "users", map[string]any{"name": n}); code != 400 || !strings.Contains(raw, "error") {
			t.Fatalf("name %q must be refused: %d %s", n, code, raw)
		}
	}
	body := map[string]any{"name": "ali", "title": "Ali", "total": 200_000_000_000, "expire": 1900000000, "reset": "monthly", "reset_day": 5, "mbit": 10,
		"attach": []map[string]any{{"node": "Jery", "inbound": "cf"}}}
	code, m, raw := e.do("POST", "users", body)
	if code != 200 || m["url"] == nil || !strings.HasPrefix(m["url"].(string), "https://sub.example.org/subpath123/") {
		t.Fatalf("create: %d %s", code, raw)
	}
	if code, _, _ := e.do("POST", "users", body); code != 409 {
		t.Errorf("a second user of the same name: %d", code)
	}
	if code, _, raw := e.do("POST", "users", map[string]any{"name": "bob", "attach": []map[string]any{{"node": "Nowhere", "inbound": "cf"}}}); code != 400 {
		t.Errorf("an unknown node: %d %s", code, raw)
	}
	u := e.users()
	if len(u) != 1 {
		t.Fatalf("list: %v", u)
	}
	// the list never carries the secret link
	if _, has := u[0].(map[string]any)["url"]; has {
		t.Error("the list must not carry links")
	}
	// update: more inbounds, then fewer (the removed key is queued for revocation)
	code, m, raw = e.do("PUT", "users/ali", map[string]any{"attach": []map[string]any{{"node": "Jery", "inbound": "cf"}, {"node": "Jery", "inbound": "app", "paths": []string{"direct"}}}, "enabled": false})
	if code != 200 || len(m["attach"].([]any)) != 2 || m["state"] != "disabled" {
		t.Fatalf("update: %d %s", code, raw)
	}
	e.do("PUT", "users/ali", map[string]any{"attach": []map[string]any{{"node": "Jery", "inbound": "app"}}})
	f, _ := users.Read(e.cfg.UsersFile)
	if len(f.Revoke) != 1 || f.Revoke[0].Inbound != "cf" || f.Revoke[0].Name != "ali" {
		t.Errorf("revoke queue: %+v", f.Revoke)
	}
	if code, _, _ := e.do("PUT", "users/ali", map[string]any{"name": "other"}); code != 400 {
		t.Errorf("rename: %d", code)
	}
	if code, _, _ := e.do("PUT", "users/ghost", map[string]any{"title": "x"}); code != 404 {
		t.Errorf("unknown user: %d", code)
	}
	if code, _, raw := e.do("PUT", "users/ali", map[string]any{"reset": "yearly"}); code != 400 {
		t.Errorf("a bad reset: %d %s", code, raw)
	}
	old := f.Find("ali").Token
	code, m, _ = e.do("POST", "users/ali/rotate-token", nil)
	if code != 200 || strings.Contains(m["url"].(string), old) {
		t.Errorf("rotate: %d", code)
	}
	e.do("POST", "users/ali/reset-usage", nil)
	f, _ = users.Read(e.cfg.UsersFile)
	if !f.Find("ali").Attach[0].NeedReset {
		t.Error("reset-usage must mark the attachment")
	}
	if code, _, _ := e.do("DELETE", "users/ali", nil); code != 200 {
		t.Errorf("delete: %d", code)
	}
	f, _ = users.Read(e.cfg.UsersFile)
	if len(f.Users) != 0 || len(f.Revoke) != 2 {
		t.Errorf("after delete: users %d revoke %+v", len(f.Users), f.Revoke)
	}
	if code, _, _ := e.do("DELETE", "users/ali", nil); code != 404 {
		t.Errorf("delete twice: %d", code)
	}
}

func TestNodesAndInbounds(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.tick()
	code, m, _ := e.do("GET", "nodes", nil)
	nodes := m["nodes"].([]any)
	if code != 200 || len(nodes) != 1 || nodes[0].(map[string]any)["ok"] != true || nodes[0].(map[string]any)["host"] != "jery" {
		t.Fatalf("nodes: %v", m)
	}
	code, m, _ = e.do("GET", "inbounds", nil)
	ibs := m["inbounds"].([]any)
	if code != 200 || len(ibs) != 2 || ibs[0].(map[string]any)["node"] != "Jery" {
		t.Fatalf("inbounds: %v", m)
	}
	// add a node with a real join string
	join := agent.Join{V: 1, Addr: "100.64.0.9:18490", Token: strings.Repeat("c", 64), SPKI: "pin"}.Encode()
	if code, _, raw := e.do("POST", "nodes", map[string]any{"name": "Hel", "join": join}); code != 200 {
		t.Fatalf("add: %d %s", code, raw)
	}
	if code, _, _ := e.do("POST", "nodes", map[string]any{"name": "Hel", "join": join}); code != 409 {
		t.Errorf("a node twice: %d", code)
	}
	if code, _, _ := e.do("POST", "nodes", map[string]any{"name": "X", "join": "hstun-pair:abc"}); code != 400 {
		t.Errorf("a pair code is no join string: %d", code)
	}
	// the join string (it holds a token) never reaches the audit log
	if b, _ := os.ReadFile(e.w.auditPath()); strings.Contains(string(b), strings.Repeat("c", 64)) || strings.Contains(string(b), "hsub-node:") {
		t.Errorf("the audit log holds a secret:\n%s", b)
	}
	e.do("PUT", "nodes/Hel", map[string]any{"enabled": false})
	if code, m, _ := e.do("GET", "nodes", nil); code != 200 || m["nodes"].([]any)[1].(map[string]any)["enabled"] != false {
		t.Errorf("disable: %v", m)
	}
	// a node that users still use is not removed without force
	e.do("POST", "users", map[string]any{"name": "ali", "attach": []map[string]any{{"node": "Hel", "inbound": "cf"}}})
	if code, _, _ := e.do("DELETE", "nodes/Hel", nil); code != 409 {
		t.Errorf("remove a used node: %d", code)
	}
	if code, _, _ := e.do("DELETE", "nodes/Hel?force=1", nil); code != 200 {
		t.Errorf("force: %d", code)
	}
	if code, _, _ := e.do("DELETE", "nodes/Hel", nil); code != 404 {
		t.Errorf("remove twice: %d", code)
	}
	// paths and sessions go to the agent
	if code, m, raw := e.do("POST", "inbounds/Jery/cf/paths", map[string]any{"id": "p2", "address": "x.example.org:443", "carriers": []string{"ws"}}); code != 200 || len(m["paths"].([]any)) != 1 {
		t.Fatalf("path add: %d %s", code, raw)
	}
	if code, _, _ := e.do("DELETE", "inbounds/Jery/cf/paths/p2", nil); code != 200 || len(e.node.paths) != 0 {
		t.Errorf("path remove: %d", code)
	}
	if code, m, _ := e.do("GET", "inbounds/Jery/cf/sessions", nil); code != 200 || len(m["sessions"].([]any)) != 1 {
		t.Errorf("sessions: %v", m)
	}
	if code, _, _ := e.do("GET", "inbounds/Ghost/cf/sessions", nil); code != 404 {
		t.Errorf("sessions of an unknown node: %d", code)
	}
}

func TestDashboardCountsAndAlerts(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.do("POST", "users", map[string]any{"name": "a", "attach": []map[string]any{{"node": "Jery", "inbound": "cf"}}, "expire": e.now.Unix() + 3*86400})
	e.do("POST", "users", map[string]any{"name": "b", "enabled": false})
	e.tick()
	code, m, _ := e.do("GET", "dashboard", nil)
	if code != 200 {
		t.Fatal(code)
	}
	us := m["users"].(map[string]any)
	if us["Total"] != float64(2) || us["Disabled"] != float64(1) || us["Expiring"] != float64(1) {
		t.Errorf("users: %v", us)
	}
	if m["nodes"].(map[string]any)["up"] != float64(1) {
		t.Errorf("nodes: %v", m["nodes"])
	}
	var text string
	for _, a := range m["alerts"].([]any) {
		text += a.(map[string]any)["text"].(string) + "|"
	}
	if !strings.Contains(text, "a expires in 3 day") {
		t.Errorf("alerts: %s", text)
	}
}

func TestSettingsOverlayAndPassword(t *testing.T) {
	e := newEnv(t)
	e.login()
	code, m, _ := e.do("GET", "settings", nil)
	if code != 200 || m["public_base"] != "https://sub.example.org" || m["base_path"] != "subpath123" {
		t.Fatalf("get: %v", m)
	}
	put := map[string]any{"public_base": "https://media.example.org", "default_title": "T", "default_interval": 6, "announce": "hello", "announce_url": "https://example.org/get",
		"announce_lang": map[string]string{"fa": "سلام"}, "mirrors": []string{"https://m1.example.org"}}
	if code, _, raw := e.do("PUT", "settings", put); code != 200 {
		t.Fatalf("put: %d %s", code, raw)
	}
	if e.reload != 1 {
		t.Errorf("the server was asked to reload %d times", e.reload)
	}
	o, err := config.ReadOverlay(e.cfg.SettingsFile)
	if err != nil || *o.PublicBase != "https://media.example.org" || o.AnnounceLang["fa"] != "سلام" || len(o.Mirrors) != 1 {
		t.Fatalf("overlay file: %v %+v", err, o)
	}
	if st, _ := os.Stat(e.cfg.SettingsFile); st.Mode().Perm() != 0o600 {
		t.Errorf("settings file mode %v", st.Mode().Perm())
	}
	bad := map[string]any{"public_base": "ftp://x", "default_title": "T", "default_interval": 6}
	if code, _, _ := e.do("PUT", "settings", bad); code != 400 {
		t.Errorf("a bad address: %d", code)
	}
	bad = map[string]any{"public_base": "", "default_title": "T", "default_interval": 0}
	if code, _, _ := e.do("PUT", "settings", bad); code != 400 {
		t.Errorf("a zero interval: %d", code)
	}
	// the new address shows up in the user links
	e.do("POST", "users", map[string]any{"name": "ali"})
	_, um, _ := e.do("GET", "users/ali", nil)
	if !strings.HasPrefix(um["url"].(string), "https://media.example.org/") || um["mirrors"].([]any)[0].(string)[:24] != "https://m1.example.org/s" {
		t.Errorf("links: %v", um)
	}

	// password
	if code, _, _ := e.do("POST", "password", map[string]string{"current": "nope nope nope", "new": "a new long password"}); code != 403 {
		t.Errorf("wrong current: %d", code)
	}
	if code, _, _ := e.do("POST", "password", map[string]string{"current": adminPass, "new": "short"}); code != 400 {
		t.Errorf("short new: %d", code)
	}
	// another browser is logged in too
	other := newEnv(t)
	_ = other
	cl2jar, _ := cookiejar.New(nil)
	cl2 := &http.Client{Jar: cl2jar}
	r, _ := cl2.Post(e.ts.URL+"/"+base+"/api/login", "application/json", strings.NewReader(`{"user":"admin","password":"`+adminPass+`"}`))
	r.Body.Close()
	if code, _, _ := e.do("POST", "password", map[string]string{"current": adminPass, "new": "a new long password"}); code != 200 {
		t.Fatalf("change: %d", code)
	}
	r, _ = cl2.Get(e.ts.URL + "/" + base + "/api/users")
	r.Body.Close()
	if r.StatusCode != 401 {
		t.Errorf("the other session must end: %d", r.StatusCode)
	}
	if code, _, _ := e.do("GET", "users", nil); code != 200 {
		t.Errorf("this session stays: %d", code)
	}
	e.csrf = ""
	e.cl.Jar, _ = cookiejar.New(nil)
	if code, _, _ := e.do("POST", "login", map[string]string{"user": "admin", "password": adminPass}); code != 401 {
		t.Errorf("the old password: %d", code)
	}
	e.now = e.now.Add(2 * time.Minute)
	if code, _, _ := e.do("POST", "login", map[string]string{"user": "admin", "password": "a new long password"}); code != 200 {
		t.Errorf("the new password: %d", code)
	}
}

func TestQRAndBackup(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.do("POST", "users", map[string]any{"name": "ali"})
	get := func(p string) (int, string, string) {
		resp, err := e.cl.Get(e.ts.URL + "/" + base + "/api/" + p)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
	}
	code, ct, body := get("users/ali/qr.svg")
	if code != 200 || ct != "image/svg+xml" || !strings.HasPrefix(body, "<svg") {
		t.Fatalf("qr: %d %s %.40s", code, ct, body)
	}
	if code, _, _ := get("users/ghost/qr.svg"); code != 404 {
		t.Errorf("qr of an unknown user: %d", code)
	}
	if code, _, _ := get("users/ali/qr.svg?mirror=1"); code != 404 {
		t.Errorf("qr of a mirror that is not set: %d", code)
	}
	code, _, body = get("backup")
	if code != 200 || !strings.Contains(body, `"users"`) || !strings.Contains(body, "ali") {
		t.Fatalf("backup: %d %.60s", code, body)
	}
	// restore it, and refuse garbage
	if code, _, raw := e.do("POST", "restore", body); code != 200 {
		t.Fatalf("restore: %d %s", code, raw)
	}
	if code, _, _ := e.do("POST", "restore", `{"users":[{"name":"bad name","token":"x"}]}`); code != 400 {
		t.Errorf("restore of a bad file: %d", code)
	}
	if len(e.users()) != 1 {
		t.Error("a refused restore must change nothing")
	}
	// downloads need a login
	e.cl.Jar, _ = cookiejar.New(nil)
	if code, _, _ := get("backup"); code != 401 {
		t.Errorf("backup without login: %d", code)
	}
	if code, _, _ := get("users/ali/qr.svg"); code != 401 {
		t.Errorf("qr without login: %d", code)
	}
}

func TestAuditAndReportsEndpoints(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.do("POST", "users", map[string]any{"name": "ali"})
	code, m, _ := e.do("GET", "audit", nil)
	es := m["entries"].([]any)
	if code != 200 || len(es) < 2 || es[0].(map[string]any)["action"] != "user-add" || es[1].(map[string]any)["action"] != "login" {
		t.Fatalf("audit: %v", m)
	}
	code, m, _ = e.do("GET", "reports?since=24h", nil)
	if code != 200 || m["enabled"] != true {
		t.Errorf("reports: %d %v", code, m)
	}
}

func TestAuthRecord(t *testing.T) {
	a, err := NewAuth("admin", "a long enough password", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !a.Check("admin", "a long enough password") || a.Check("admin", "A long enough password") || a.Check("root", "a long enough password") {
		t.Error("Check")
	}
	if _, err := NewAuth("admin", "short", time.Now()); err == nil {
		t.Error("a short password was accepted")
	}
	if _, err := NewAuth("ad min", "a long enough password", time.Now()); err == nil {
		t.Error("a user name with a space was accepted")
	}
	p := filepath.Join(t.TempDir(), "a.json")
	if err := WriteAuth(p, a); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "long enough") {
		t.Error("the file must not hold the password")
	}
	if got, err := ReadAuth(p); err != nil || !got.Check("admin", "a long enough password") {
		t.Errorf("read back: %v", err)
	}
	if pw, err := RandomPassword(); err != nil || len(pw) != 20 {
		t.Errorf("random password: %q %v", pw, err)
	}
}

// ---- batch 1: findings of the review ----

func (e *env) doBG(method, path string) int {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+"/"+base+"/api/"+path, nil)
	req.Header.Set("X-Hsub-Background", "1")
	resp, err := e.cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestOpenTabDoesNotKeepALoginAliveForEver(t *testing.T) {
	e := newEnv(t)
	e.login()
	// the page's refresh timer asks every 15 s: it must not extend the idle time
	for i := 0; i < 3; i++ {
		e.now = e.now.Add(15 * time.Minute)
		if code := e.doBG("GET", "dashboard"); code != 200 {
			t.Fatalf("after %d refreshes: %d", i+1, code)
		}
	}
	e.now = e.now.Add(30 * time.Minute) // 75 minutes in, the idle time is 1 hour and only refreshes happened
	if code, _, _ := e.do("GET", "users", nil); code != 401 {
		t.Errorf("refreshes alone must not keep the login: %d", code)
	}
	// real use does extend it, up to an absolute limit
	e.now = e.now.Add(2 * time.Minute)
	e.login()
	for i := 0; i < 300; i++ {
		e.now = e.now.Add(50 * time.Minute)
		if code, _, _ := e.do("GET", "users", nil); code != 200 {
			if e.now.Sub(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)) < maxSessionAge {
				t.Fatalf("ended too early at %v: %d", e.now, code)
			}
			return
		}
	}
	t.Error("a session must end after the absolute limit even when it is used all the time")
}

func TestPasswordResetFromTheCommandLineEndsWebSessions(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code, _, _ := e.do("GET", "users", nil); code != 200 {
		t.Fatal(code)
	}
	// hstun panel web set-password runs in another process and writes the file
	e.now = e.now.Add(time.Minute)
	a, err := NewAuth("admin", "another long password", e.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteAuth(e.cfg.Panel.AuthFile, a); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(10 * time.Second) // past the 5 s the file's time is cached
	if code, _, _ := e.do("GET", "users", nil); code != 401 {
		t.Errorf("a login made before the password changed must end: %d", code)
	}
}

func TestLoginLimitCountsAnIPv6NetworkOnceAndEveryoneTogether(t *testing.T) {
	e := newEnv(t)
	for i, ip := range []string{"2001:db8:1:2::1", "2001:db8:1:2::2", "2001:db8:1:2:aaaa::3", "2001:db8:1:2::4", "2001:db8:1:2::5"} {
		if !e.w.allowLogin(ip) {
			t.Fatalf("attempt %d refused too early", i+1)
		}
	}
	if e.w.allowLogin("2001:db8:1:2::99") {
		t.Error("a sixth attempt from the same /64 must be refused")
	}
	if !e.w.allowLogin("2001:db8:1:3::1") {
		t.Error("another /64 has its own budget")
	}
	// many addresses together: 60 a minute in all
	e.now = e.now.Add(2 * time.Minute)
	n := 0
	for i := 0; i < 200; i++ {
		if e.w.allowLogin(fmt.Sprintf("198.51.%d.%d", i/250, i%250)) {
			n++
		}
	}
	if n != 60 {
		t.Errorf("%d attempts allowed in a minute from 200 different addresses, want 60", n)
	}
}

func TestFailedLoginAuditHoldsOnlyWhatLooksLikeAName(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "login", map[string]string{"user": "mypassword is correct horse", "password": "x"})
	e.now = e.now.Add(2 * time.Minute)
	e.do("POST", "login", map[string]string{"user": "mallory", "password": "x"})
	e.login()
	b, _ := os.ReadFile(e.w.auditPath())
	if strings.Contains(string(b), "correct horse") {
		t.Errorf("a password typed into the name box reached the log:\n%s", b)
	}
	if !strings.Contains(string(b), `"target":"mallory"`) || !strings.Contains(string(b), "(not a name)") {
		t.Errorf("audit:\n%s", b)
	}
}

func TestRestoreRevokesWhatTheBackupDoesNotHave(t *testing.T) {
	e := newEnv(t)
	e.login()
	e.do("POST", "users", map[string]any{"name": "ali", "attach": []map[string]any{{"node": "Jery", "inbound": "cf"}}})
	e.do("POST", "users", map[string]any{"name": "bob", "attach": []map[string]any{{"node": "Jery", "inbound": "cf"}}})
	// a backup made when only ali existed, with ali on another inbound
	old := &users.File{Nodes: []users.Node{{Name: "Jery", Addr: "j.example:1", Token: "tok", SPKI: "pin", Enabled: true, Added: e.now}}}
	tok, _ := users.NewToken()
	old.Users = []users.User{{Name: "ali", Token: tok, Enabled: true, Created: e.now, Attach: []users.Attach{{Node: "Jery", Inbound: "app"}}}}
	raw, _ := json.Marshal(old)
	if code, _, body := e.do("POST", "restore", string(raw)); code != 200 {
		t.Fatalf("restore: %d %s", code, body)
	}
	f, _ := users.Read(e.cfg.UsersFile)
	have := map[string]bool{}
	for _, r := range f.Revoke {
		have[r.Node+"/"+r.Inbound+"/"+r.Name] = true
	}
	if !have["Jery/cf/ali"] || !have["Jery/cf/bob"] || have["Jery/app/ali"] {
		t.Errorf("the keys that the backup does not have must be queued for revocation, the one it has must not: %+v", f.Revoke)
	}
	// a node with a broken address is refused
	bad := `{"nodes":[{"name":"X","addr":"nope","token":"t","spki":"s","enabled":true}],"users":[]}`
	if code, _, _ := e.do("POST", "restore", bad); code != 400 {
		t.Errorf("a bad node address: %d", code)
	}
}
