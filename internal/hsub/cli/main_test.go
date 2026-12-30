package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/server"
	"hstun/internal/hsub/users"
	"hstun/internal/hsub/web"
)

const pairSecret = "deadbeefcafe0011"

func pairCode() string {
	b := base64.StdEncoding.EncodeToString([]byte("server=h.example.org:443\ncarrier=ws\nsecret=" + pairSecret + "\nuser=0123456789abcdef\n"))
	return "hstun-pair:" + b
}

type tenv struct {
	cfgPath string
	users   string
	t       *testing.T
}

func newTenv(t *testing.T, extra string) *tenv {
	dir := t.TempDir()
	e := &tenv{cfgPath: filepath.Join(dir, "hsub.toml"), users: filepath.Join(dir, "users.json"), t: t}
	toml := fmt.Sprintf("base_path = \"basepath1\"\nusers_file = %q\npublic_base = \"https://sub.example.org\"\n%s", e.users, extra)
	if err := os.WriteFile(e.cfgPath, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *tenv) hsub(args ...string) string {
	e.t.Helper()
	out, err := e.try(args...)
	if err != nil {
		e.t.Fatalf("hsub %v: %v\n%s", args, err, out)
	}
	return out
}

func (e *tenv) try(args ...string) (string, error) {
	var out bytes.Buffer
	err := run(append(args, "-config", e.cfgPath), &out, io.Discard)
	return out.String(), err
}

// a fake node for the commands that ask an agent
type fakeNode struct {
	panel.NodeAPI
	down bool
}

func (f fakeNode) Info(context.Context) (panel.Info, error) {
	if f.down {
		return panel.Info{}, errors.New("agent unreachable: connection refused")
	}
	return panel.Info{Agent: "0.3.0", Host: "jery", Uptime: 90}, nil
}

func (f fakeNode) Inbounds(context.Context) ([]agent.Inbound, error) {
	return []agent.Inbound{{ID: "cf", Role: "exit", Mode: "cloudflared", Listen: "127.0.0.1:18444", Version: "0.11.0", Healthy: true, Users: 2,
		Paths: []agent.Path{{ID: "cf"}}}, {ID: "app", Mode: "direct", Healthy: true}}, nil
}

var joinOf = agent.Join{V: 1, Addr: "100.64.0.9:18490", Token: strings.Repeat("a", 64), SPKI: "pin"}.Encode()

func (e *tenv) node(name string) {
	e.t.Helper()
	stdin = strings.NewReader(joinOf)
	defer func() { stdin = os.Stdin }()
	e.hsub("node", "add", name, "--join", "-")
}

func useFakeNode(t *testing.T, f fakeNode) {
	old := nodeAPI
	nodeAPI = func(users.Node) panel.NodeAPI { return f }
	t.Cleanup(func() { nodeAPI = old })
}

func TestNodeAddListShowRemove(t *testing.T) {
	useFakeNode(t, fakeNode{})
	e := newTenv(t, "")
	stdin = strings.NewReader(joinOf + "\n")
	defer func() { stdin = os.Stdin }()
	out := e.hsub("node", "add", "Jery", "--join", "-")
	if !strings.Contains(out, "2 inbound(s) cf app") || strings.Contains(out, strings.Repeat("a", 64)) {
		t.Fatalf("add: %q", out)
	}
	if _, err := e.try("node", "add", "Jery", "--join", joinOf); err == nil {
		t.Fatal("a node can be added once")
	}
	if _, err := e.try("node", "add", "bad name", "--join", joinOf); err == nil {
		t.Fatal("a bad node name was accepted")
	}
	if _, err := e.try("node", "add", "X", "--join", "hstun-pair:abc"); err == nil {
		t.Fatal("a pair code is not a join string")
	}
	list := e.hsub("node", "list")
	if !strings.Contains(list, "Jery") || !strings.Contains(list, "100.64.0.9:18490") || strings.Contains(list, strings.Repeat("a", 64)) {
		t.Fatalf("list: %s", list)
	}
	show := e.hsub("node", "show", "Jery")
	if !strings.Contains(show, "Jery/cf") || !strings.Contains(show, "cloudflared") || strings.Contains(show, strings.Repeat("a", 64)) {
		t.Fatalf("show: %s", show)
	}
	inb := e.hsub("inbound", "list")
	if !strings.Contains(inb, "Jery/cf") || !strings.Contains(inb, "Jery/app") {
		t.Fatalf("inbound list: %s", inb)
	}
	e.hsub("node", "disable", "Jery")
	if !strings.Contains(e.hsub("node", "list"), "disabled") {
		t.Fatal("disable")
	}
	e.hsub("node", "enable", "Jery")
	e.hsub("user", "add", "ali", "--attach", "Jery/cf")
	if _, err := e.try("node", "remove", "Jery"); err == nil {
		t.Fatal("a node with users was removed")
	}
	e.hsub("node", "remove", "Jery", "--force")
	if !strings.Contains(e.hsub("user", "show", "ali"), "name:") || strings.Contains(e.hsub("user", "show", "ali"), "inbound:") {
		t.Fatal("--force must drop the attachments")
	}
}

func TestNodeAddRefusesAnUnreachableAgent(t *testing.T) {
	useFakeNode(t, fakeNode{down: true})
	e := newTenv(t, "")
	stdin = strings.NewReader(joinOf)
	defer func() { stdin = os.Stdin }()
	if _, err := e.try("node", "add", "Jery", "--join", "-"); err == nil {
		t.Fatal("a node whose agent does not answer was saved")
	}
	stdin = strings.NewReader(joinOf)
	e.hsub("node", "add", "Jery", "--join", "-", "--no-check")
}

func TestUserAttachDetachAndLimits(t *testing.T) {
	useFakeNode(t, fakeNode{})
	e := newTenv(t, "")
	e.node("Jery")
	e.node("Helsinki")
	out := e.hsub("user", "add", "ali", "--attach", "Jery/cf", "--total", "200GB", "--expire", "2027-03-30", "--reset", "monthly", "--reset-day", "5", "--title", "Ali")
	if !strings.Contains(out, "https://sub.example.org/basepath1/") || !strings.Contains(out, "within a minute") {
		t.Fatalf("add: %s", out)
	}
	f, _ := users.Read(e.users)
	u := f.Find("ali")
	if u.Total != 200_000_000_000 || u.Reset != "monthly" || u.ResetDay != 5 || len(u.Attach) != 1 || u.Expire != time.Date(2027, 3, 30, 23, 59, 59, 0, time.UTC).Unix() {
		t.Fatalf("%+v", u)
	}
	// only Jery: nothing on Helsinki
	list := e.hsub("user", "list")
	if !strings.Contains(list, "Jery/cf") || strings.Contains(list, "Helsinki") || !strings.Contains(list, "0 B / 200.00 GB") || !strings.Contains(list, "2027-03-30") {
		t.Fatalf("list:\n%s", list)
	}
	e.hsub("user", "attach", "ali", "Helsinki/app:direct")
	e.hsub("user", "attach", "ali", "Helsinki/app:direct,cf") // attaching again only changes the paths
	f, _ = users.Read(e.users)
	if got := f.Find("ali").Attach; len(got) != 2 || len(got[1].Paths) != 2 {
		t.Fatalf("%+v", got)
	}
	if _, err := e.try("user", "attach", "ali", "Nowhere/cf"); err == nil {
		t.Fatal("an unknown node was accepted")
	}
	if _, err := e.try("user", "attach", "ali", "Jery"); err == nil {
		t.Fatal("a spec without an inbound was accepted")
	}
	e.hsub("user", "detach", "ali", "Helsinki/app")
	f, _ = users.Read(e.users)
	if len(f.Find("ali").Attach) != 1 || len(f.Revoke) != 1 || f.Revoke[0] != (users.Revoke{Node: "Helsinki", Inbound: "app", Name: "ali", Since: f.Revoke[0].Since}) {
		t.Fatalf("detach must queue the revocation: %+v %+v", f.Find("ali").Attach, f.Revoke)
	}
	if _, err := e.try("user", "detach", "ali", "Helsinki/app"); err == nil {
		t.Fatal("detaching what is not attached was accepted")
	}
	// set changes only what is given
	e.hsub("user", "set", "ali", "--total", "none")
	f, _ = users.Read(e.users)
	if u := f.Find("ali"); u.Total != 0 || u.Reset != "monthly" || u.Title != "Ali" {
		t.Fatalf("%+v", u)
	}
	e.hsub("user", "reset-usage", "ali")
	f, _ = users.Read(e.users)
	if !f.Find("ali").Attach[0].NeedReset {
		t.Fatal("reset-usage must mark the attachment")
	}
	// removing the user queues the revocation of the key that is left
	e.hsub("user", "remove", "ali")
	f, _ = users.Read(e.users)
	if len(f.Users) != 0 || len(f.Revoke) != 2 {
		t.Fatalf("remove: %+v", f.Revoke)
	}
	e.hsub("user", "add", "bob", "--attach", "Jery/cf")
	e.hsub("user", "remove", "bob", "--keep-keys")
	f, _ = users.Read(e.users)
	if len(f.Revoke) != 2 {
		t.Fatalf("--keep-keys must not queue a revocation: %+v", f.Revoke)
	}
}

func TestUserLimitsAreChecked(t *testing.T) {
	e := newTenv(t, "")
	for _, args := range [][]string{
		{"user", "add", "a", "--total", "lots"}, {"user", "add", "a", "--expire", "tomorrow"}, {"user", "add", "a", "--reset", "yearly"},
		{"user", "add", "a", "--reset-day", "31"}, {"user", "add", "bad name"}, {"user", "add", "a", "--attach", "nonode"}, {"user", "add", "version"}, {"user", "add", "restart"},
	} {
		if _, err := e.try(args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	for in, want := range map[string]int64{"50GB": 50e9, "1.5TB": 15e11, "200MiB": 200 << 20, "123456": 123456, "none": 0, "2gb": 2e9} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v", in, got, err)
		}
	}
}

func TestUserLifecycle(t *testing.T) {
	e := newTenv(t, "")
	out := e.hsub("user", "add", "alice", "--hstun-pair", pairCode(), "--hstun-name", "Phone", "--title", "Alice")
	m := regexp.MustCompile(`https://sub\.example\.org/basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no URL in %q", out)
	}
	tok := m[1]
	if url := strings.TrimSpace(e.hsub("user", "show", "alice", "--url")); url != "https://sub.example.org/basepath1/"+tok {
		t.Fatal(url)
	}
	for _, args := range [][]string{{"user", "list"}, {"user", "show", "alice"}} {
		o := e.hsub(args...)
		for _, leak := range []string{pairSecret, tok} {
			if strings.Contains(o, leak) {
				t.Fatalf("%v prints %q:\n%s", args, leak, o)
			}
		}
	}
	if _, err := e.try("user", "add", "alice"); err == nil {
		t.Fatal("duplicate user accepted")
	}
	e.hsub("user", "disable", "alice")
	if !strings.Contains(e.hsub("user", "list"), "disabled") {
		t.Fatal("disable")
	}
	e.hsub("user", "enable", "alice")
	out = e.hsub("user", "rotate-token", "alice")
	if strings.Contains(out, tok) || !strings.Contains(out, "https://sub.example.org/basepath1/") {
		t.Fatal(out)
	}
	e.hsub("user", "remove", "alice")
	if _, err := e.try("user", "show", "alice"); err == nil {
		t.Fatal("removed user still there")
	}
}

// The CLI writes the file, the server serves what is in it: the lines the reconciler cached for an attachment reach the subscription.
func TestEndToEnd(t *testing.T) {
	useFakeNode(t, fakeNode{})
	e := newTenv(t, "[decoy]\nmin_delay_ms = 0\nmax_delay_ms = 0\n")
	e.node("Jery")
	out := e.hsub("user", "add", "alice", "--attach", "Jery/cf", "--hstun-pair", pairCode(), "--hstun-name", "Phone", "--total", "100GB")
	tok := regexp.MustCompile(`basepath1/([A-Za-z0-9_-]{22,})`).FindStringSubmatch(out)[1]
	// what the reconciler would have written after its first pass
	if err := users.Update(e.users, func(f *users.File) error {
		a := &f.Find("alice").Attach[0]
		a.Lines = []users.HLine{{Name: "Jery · chunk CF", Line: lineOf("cf.example.org:443", "Jery · chunk CF")}}
		a.Up, a.Down, a.State = 5, 7, "ok"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(e.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/basepath1/" + tok)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	raw, _ := base64.StdEncoding.DecodeString(string(b))
	lines := strings.Split(string(raw), "\n")
	if resp.StatusCode != 200 || len(lines) != 2 || !strings.HasSuffix(lines[0], "#Phone") || !strings.Contains(lines[1], "Jery") {
		t.Fatalf("%d %q", resp.StatusCode, lines)
	}
	if got := resp.Header.Get("Subscription-Userinfo"); got != "upload=5; download=7; total=100000000000" {
		t.Fatalf("%q", got)
	}
	// rotate: the old URL becomes a decoy once the server reloads
	e.hsub("user", "rotate-token", "alice")
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	resp, _ = http.Get(ts.URL + "/basepath1/" + tok)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("old token still works", resp.Status)
	}
}

func TestUsageErrors(t *testing.T) {
	var out bytes.Buffer
	if err := run(nil, &out, io.Discard); err == nil {
		t.Fatal("no command accepted")
	}
	if err := run([]string{"frobnicate"}, &out, io.Discard); err == nil {
		t.Fatal("unknown command accepted")
	}
	out.Reset()
	if err := run([]string{"help"}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "hstun panel") {
		t.Fatal(err)
	}
}

func lineOf(server, name string) string {
	b := base64.StdEncoding.EncodeToString([]byte("server=" + server + "\ncarrier=ws\nsecret=" + pairSecret + "\nuser=0123456789abcdef\n"))
	return "hstun://" + b + "#" + strings.ReplaceAll(name, " ", "%20")
}

func TestSetHStunFromFileAndStdin(t *testing.T) {
	e := newTenv(t, "")
	e.hsub("user", "add", "alice", "--hstun-pair", pairCode(), "--hstun-name", "Old")
	dir := t.TempDir()
	l1, l2, l3 := lineOf("a.example.org:443", "Helsinki - ws direct"), lineOf("cf.example.org:443", "Helsinki - chunk CF"), lineOf("j.example.org:443", "Jery - ws direct")
	f1 := filepath.Join(dir, "lines.txt")
	_ = os.WriteFile(f1, []byte("# private\n"+l1+"\n"+l2+"\n"), 0o600)
	out := e.hsub("user", "set-hstun", "alice", "--file", f1)
	if !strings.Contains(out, "updated") || strings.Contains(out, pairSecret) {
		t.Fatal(out)
	}
	show := e.hsub("user", "show", "alice")
	if strings.Contains(show, "Old") || !strings.Contains(show, "Helsinki - ws direct") || !strings.Contains(show, "Helsinki - chunk CF") {
		t.Fatalf("--file did not replace:\n%s", show)
	}
	// --add-file from stdin in the --json form, with one duplicate that is not added twice
	js := `{"private":true,"user":"alice","lines":[{"name":"Jery - ws direct","line":"` + l3 + `"},{"name":"x","line":"` + l1 + `"}]}`
	stdin = strings.NewReader(js)
	defer func() { stdin = os.Stdin }()
	e.hsub("user", "set-hstun", "alice", "--add-file", "-")
	list := e.hsub("user", "show", "alice")
	if strings.Count(list, "hstun:") != 3 || strings.Contains(list, "renamed") || !strings.Contains(list, "Jery - ws direct") || !strings.Contains(list, "Helsinki - chunk CF") {
		t.Fatalf("--add-file:\n%s", list)
	}
	// replacing from stdin again leaves exactly those lines
	stdin = strings.NewReader(l3 + "\n")
	e.hsub("user", "set-hstun", "alice", "--file", "-")
	if got := e.hsub("user", "show", "alice"); strings.Count(got, "hstun:") != 1 {
		t.Fatalf("replace:\n%s", got)
	}
	// errors leave the user as it is
	for _, args := range [][]string{
		{"user", "set-hstun", "alice", "--file", filepath.Join(dir, "missing")},
		{"user", "set-hstun", "alice", "--file", f1, "--add-file", f1},
		{"user", "set-hstun", "nobody", "--file", f1},
	} {
		if _, err := e.try(args...); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	bad := filepath.Join(dir, "bad.txt")
	_ = os.WriteFile(bad, []byte("vless://u@h:1#x\n"), 0o600)
	if _, err := e.try("user", "set-hstun", "alice", "--file", bad); err == nil {
		t.Fatal("accepted a non-hstun line")
	}
	if got := e.hsub("user", "show", "alice"); strings.Count(got, "hstun:") != 1 {
		t.Fatalf("a failed import changed the user:\n%s", got)
	}
}

func TestUserShowURLMirrors(t *testing.T) {
	e := newTenv(t, "mirrors = [\"https://m1.example.org\", \"https://m2.example.org/\"]\n")
	e.hsub("user", "add", "alice")
	lines := strings.Fields(e.hsub("user", "show", "alice", "--url"))
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "https://sub.example.org/basepath1/") {
		t.Fatal(lines)
	}
	tok := strings.TrimPrefix(lines[0], "https://sub.example.org/basepath1/")
	if lines[1] != "https://m1.example.org/basepath1/"+tok || lines[2] != "https://m2.example.org/basepath1/"+tok {
		t.Fatal(lines)
	}
}

func TestCheckReportsOldConfigKeys(t *testing.T) {
	e := newTenv(t, "user_agent = \"x\"\n")
	out := e.hsub("check")
	if !strings.Contains(out, "ignored (the 3x-ui sync was removed): user_agent") || !strings.Contains(out, "0 users and 0 nodes") {
		t.Fatal(out)
	}
}

func TestPanelPasswordAndShow(t *testing.T) {
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth.json")
	e := newTenv(t, "[panel]\nenabled = true\nbase_path = \"panelbase1\"\nlisten = \"127.0.0.1:18481\"\nauth_file = "+fmt.Sprintf("%q", auth)+"\n")
	if out := e.hsub("web", "show"); !strings.Contains(out, "panel:    on") || !strings.Contains(out, "http://127.0.0.1:18481/panelbase1/") || !strings.Contains(out, "not set yet") {
		t.Fatal(out)
	}
	stdin = strings.NewReader("short\n")
	defer func() { stdin = os.Stdin }()
	if _, err := e.try("web", "set-password", "--password-file", "-"); err == nil {
		t.Fatal("a short password was accepted")
	}
	stdin = strings.NewReader("a long enough password\n")
	out := e.hsub("web", "set-password", "--password-file", "-", "--user", "boss")
	if strings.Contains(out, "long enough") || !strings.Contains(out, "boss is set") {
		t.Fatal(out)
	}
	a, err := web.ReadAuth(auth)
	if err != nil || a.User != "boss" || !a.Check("boss", "a long enough password") {
		t.Fatalf("auth file: %v %+v", err, a)
	}
	out = e.hsub("web", "set-password", "--random")
	m := regexp.MustCompile(`password: (\S{20})\n`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no random password shown: %q", out)
	}
	if a, _ := web.ReadAuth(auth); !a.Check("admin", m[1]) {
		t.Fatal("the random password does not work")
	}
	if !strings.Contains(e.hsub("web", "show"), "account:  set") {
		t.Fatal("show after the password")
	}
}

func TestPanelConfigIsChecked(t *testing.T) {
	for _, extra := range []string{
		"[panel]\nenabled = true\nbase_path = \"x\"\n",                            // too short
		"[panel]\nenabled = true\nbase_path = \"basepath1\"\n",                    // the same as the subscription path
		"[panel]\nenabled = true\nbase_path = \"panelbase1\"\ntls_cert = \"c\"\n", // a certificate without a key
		"[panel]\nenabled = true\nbase_path = \"panelbase1\"\nlisten = \"nope\"\n",
	} {
		e := newTenv(t, extra)
		if _, err := e.try("check"); err == nil {
			t.Errorf("accepted:\n%s", extra)
		}
	}
}
