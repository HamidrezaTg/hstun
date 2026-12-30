package panel

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/users"
)

// fakeCtl imitates the output of hstun-ctl for one instance, so the whole chain
// reconciler -> HTTPS client -> real agent API -> hstun-ctl driver can run in a test.
type fakeCtl struct {
	mu    sync.Mutex
	users []*fcUser
	next  int
}

type fcUser struct {
	id, name, expires, state, reset string
	mbit                            int
	quota, up, down                 int64
}

func (f *fakeCtl) Run(_ context.Context, _ string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) >= 2 && args[0] == "--name" {
		args = args[2:]
	}
	fail := func(msg string) ([]byte, []byte, error) {
		return nil, []byte("[hstun] " + msg + "\n"), fmt.Errorf("exit status 1")
	}
	find := func(name string) *fcUser {
		var hit *fcUser
		for _, u := range f.users {
			if u.name == name && (hit == nil || u.state == "active") {
				hit = u
			}
		}
		return hit
	}
	arg := func(flag string) (string, bool) {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1], true
			}
		}
		return "", false
	}
	switch {
	case args[0] == "status":
		return []byte("instance   cf   role exit\nbinary     hstun 0.11.0   /usr/local/bin/hstun\nhstun-cf-exit.service                    active\n"), nil, nil
	case args[0] == "path":
		return []byte("ID  ADDRESS  TLS  CARRIERS  EDGES  LABEL\ncf  x.example.org:443  system  chunk  -  CF\n"), nil, nil
	case args[0] == "user" && args[1] == "list":
		var sb strings.Builder
		sb.WriteString("ID NAME CREATED EXPIRES MBIT STATE USED/QUOTA RESET LAST SEEN\n")
		for _, u := range f.users {
			fmt.Fprintf(&sb, "%s %s 2026-12-30T00:00:00Z %s %d %s - - -\n", u.id, u.name, u.expires, u.mbit, u.state)
		}
		return []byte(sb.String()), nil, nil
	case args[0] == "user" && args[1] == "usage":
		var parts []string
		for _, u := range f.users {
			over := u.quota > 0 && u.up+u.down >= u.quota
			parts = append(parts, fmt.Sprintf(`{"id":%q,"name":%q,"up":%d,"down":%d,"quota":%d,"reset":%q,"over_quota":%v,"sessions":0,"lifetime_up":%d,"lifetime_down":%d}`, u.id, u.name, u.up, u.down, u.quota, u.reset, over, u.up, u.down))
		}
		return []byte(`{"now":1,"users":[` + strings.Join(parts, ",") + `]}`), nil, nil
	case args[0] == "user" && args[1] == "add":
		if u := find(args[2]); u != nil && u.state == "active" {
			return fail("user " + args[2] + " exists")
		}
		f.next++
		u := &fcUser{id: fmt.Sprintf("%012x", f.next), name: args[2], state: "active", expires: "never", reset: ""}
		if v, ok := arg("--expires"); ok {
			if strings.HasSuffix(v, "d") {
				u.expires = "2027-03-30T00:00:00Z"
			} else {
				u.expires = v + "T00:00:00Z"
			}
		}
		if v, ok := arg("--mbit"); ok {
			u.mbit, _ = strconv.Atoi(v)
		}
		if v, ok := arg("--quota"); ok {
			u.quota, _ = strconv.ParseInt(v, 10, 64)
		}
		f.users = append(f.users, u)
		return []byte("\nhstun-pair:SECRETSECRETSECRET\n"), []byte("[hstun] user added\n"), nil
	case args[0] == "user" && args[1] == "set":
		u := find(args[2])
		if u == nil || u.state != "active" {
			return fail("user " + args[2] + " is not active")
		}
		if v, ok := arg("--quota"); ok {
			if v == "none" {
				u.quota = 0
			} else {
				u.quota, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		if v, ok := arg("--expires"); ok {
			u.expires = "never"
			if v != "never" {
				u.expires = v + "T00:00:00Z"
			}
		}
		return nil, []byte("[hstun] ok\n"), nil
	case args[0] == "user" && args[1] == "reset-usage":
		if u := find(args[2]); u != nil {
			u.up, u.down = 0, 0
		}
		return nil, nil, nil
	case args[0] == "user" && args[1] == "revoke":
		u := find(args[2])
		if u == nil {
			return fail("no active user named " + args[2])
		}
		u.state = "revoked"
		return nil, nil, nil
	case args[0] == "user" && args[1] == "lines":
		u := find(args[2])
		if u == nil || u.state != "active" {
			return fail("no active user named " + args[2])
		}
		label, _ := arg("--label")
		body := base64.StdEncoding.EncodeToString([]byte("server=x.example.org:443\nsecret=" + u.id + "\n"))
		return []byte(fmt.Sprintf(`{"private":true,"user":%q,"exit":%q,"lines":[{"name":%q,"path":"cf","carrier":"chunk","server":"x.example.org:443","line":"hstun://%s#%s"}]}`, u.name, label, label+" · chunk CF", body, label)), nil, nil
	}
	return fail("unknown command " + strings.Join(args, " "))
}

func (f *fakeCtl) use(name string, up, down int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u.name == name && u.state == "active" {
			u.up, u.down = up, down
		}
	}
}

func (f *fakeCtl) get(name string) *fcUser {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		if u.name == name && u.state == "active" {
			c := *u
			return &c
		}
	}
	return nil
}

// realAgent starts the real agent API on a TLS test server over a fake hstun-ctl and returns a node pointing at it.
func realAgent(t *testing.T, name string, fc *fakeCtl) users.Node {
	t.Helper()
	etc := t.TempDir()
	dir := filepath.Join(etc, "hstun-cf")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "install.conf"), []byte("ROLE=exit\nMODE=cloudflared\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// byte counting on, as on every exit that has users with quotas
	if err := os.WriteFile(filepath.Join(dir, "server.toml"), []byte("[server]\nusers_file = \"/x/users.tsv\"\nusage_file = \"/x/usage.json\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctl := &agent.Ctl{Etc: etc, CtlBin: "hstun-ctl", Run: fc, CacheTTL: 0}
	api, err := agent.NewAPI(ctl, quiet(), strings.Repeat("a", 64), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(api.Handler())
	t.Cleanup(srv.Close)
	cert, err := x509.ParseCertificate(srv.TLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return users.Node{Name: name, Addr: strings.TrimPrefix(srv.URL, "https://"), Token: strings.Repeat("a", 64), SPKI: agent.SPKIPin(cert), Enabled: true, Added: time.Now()}
}

// The whole chain, with a real agent API and HTTPS client: attach, key, lines, usage, total quota, cut, reset, detach.
func TestFullChainThroughTheRealAgent(t *testing.T) {
	fc := &fakeCtl{}
	node := realAgent(t, "Jery", fc)
	path := filepath.Join(t.TempDir(), "users.json")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	f := &users.File{Nodes: []users.Node{node}}
	tok, _ := users.NewToken()
	f.Users = []users.User{{Name: "ali", Token: tok, Enabled: true, Created: now, Total: 1000, Reset: "monthly", Expire: time.Date(2027, 3, 29, 9, 0, 0, 0, time.UTC).Unix(),
		Attach: []users.Attach{{Node: "Jery", Inbound: "cf"}}}}
	if err := users.Write(path, f); err != nil {
		t.Fatal(err)
	}
	r := New(path, quiet())
	r.Now = func() time.Time { return now }
	tick := func() {
		t.Helper()
		if err := r.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	k := fc.get("ali")
	if k == nil || k.expires != "2027-03-30T00:00:00Z" || k.quota != 0 {
		t.Fatalf("key on the exit: %+v", k)
	}
	read := func() users.User {
		t.Helper()
		f, err := users.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		return *f.Find("ali")
	}
	u := read()
	a := u.Attach[0]
	if a.State != "ok" || a.Err != "" || len(a.Lines) != 1 || a.Lines[0].Name != "Jery · chunk CF" || a.KeyID != k.id {
		t.Fatalf("attach: %+v", a)
	}
	// the exit counted traffic: the panel sees it
	fc.use("ali", 400, 700)
	tick()
	u = read()
	if !u.Over || u.Attach[0].State != "cut" || u.Attach[0].Up != 400 {
		t.Fatalf("over the total of 1000: %+v", u)
	}
	if k := fc.get("ali"); k.quota != 1100 {
		t.Fatalf("the exit must refuse the key now: %+v", k)
	}
	// the month ends: usage zeroed, key usable again, same key
	now = time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC)
	tick()
	u = read()
	if u.Over || u.Attach[0].State != "ok" || u.Attach[0].KeyID != k.id {
		t.Fatalf("after the reset: %+v", u)
	}
	if k := fc.get("ali"); k.quota != 0 || k.up != 0 {
		t.Fatalf("after the reset the exit: %+v", k)
	}
	// detach: the key is revoked on the exit
	if err := users.Update(path, func(f *users.File) error {
		f.Find("ali").Attach = nil
		f.AddRevoke("Jery", "cf", "ali", now.Unix())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tick()
	if fc.get("ali") != nil {
		t.Error("the key must be revoked")
	}
	if f, _ := users.Read(path); len(f.Revoke) != 0 {
		t.Errorf("revoke list: %+v", f.Revoke)
	}
	// a wrong token is the agent's decoy 404, which the client reports as an error, and the user keeps its cache
	bad := node
	bad.Token = strings.Repeat("b", 64)
	if _, err := NewHTTPNode(bad).Inbounds(context.Background()); err == nil {
		t.Error("a wrong token must be refused")
	}
	wrongPin := node
	wrongPin.SPKI = "AAAA"
	if _, err := NewHTTPNode(wrongPin).Inbounds(context.Background()); err == nil {
		t.Error("a wrong pin must be refused")
	}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
