package users

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mk(t *testing.T, name string) User {
	tok, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return User{Name: name, Token: tok, Enabled: true, Created: time.Now().UTC()}
}

func TestTokenAndLookup(t *testing.T) {
	a, b := mk(t, "a"), mk(t, "b")
	if len(a.Token) < 22 || a.Token == b.Token {
		t.Fatal("weak tokens")
	}
	f := &File{Users: []User{a, b}}
	if u := f.Lookup(b.Token); u == nil || u.Name != "b" {
		t.Fatal("lookup b")
	}
	for _, bad := range []string{"", a.Token[:10], a.Token + "x", "zzz"} {
		if f.Lookup(bad) != nil {
			t.Fatalf("matched %q", bad)
		}
	}
}

func TestWriteAtomic0600AndReload(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	if err := Update(p, func(f *File) error { f.Users = append(f.Users, mk(t, "x")); return nil }); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	s1 := StatStamp(p)
	time.Sleep(10 * time.Millisecond)
	if err := Update(p, func(f *File) error { f.Users = append(f.Users, mk(t, "y")); return nil }); err != nil {
		t.Fatal(err)
	}
	if s1 == StatStamp(p) {
		t.Fatal("stamp did not change")
	}
	f, err := Read(p)
	if err != nil || len(f.Users) != 2 {
		t.Fatal(err, f)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".users-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}

func TestValidateRejects(t *testing.T) {
	u := mk(t, "a")
	node := Node{Name: "J", Addr: "h:1", Token: "t", SPKI: "s", Enabled: true}
	withAttach := func(a Attach) File {
		x := u
		x.Attach = []Attach{a}
		return File{Nodes: []Node{node}, Users: []User{x}}
	}
	bad := []File{
		{Users: []User{{Name: "a b", Token: u.Token}}},
		{Users: []User{{Name: "a", Token: "short"}}},
		{Users: []User{u, u}},
		{Users: []User{{Name: "a", Token: u.Token, Reset: "yearly"}}},
		{Users: []User{{Name: "a", Token: u.Token, Total: -1}}},
		{Nodes: []Node{{Name: "bad name", Addr: "h:1", Token: "t", SPKI: "s"}}},
		{Nodes: []Node{{Name: "J"}}},
		{Nodes: []Node{node, node}},
		withAttach(Attach{Node: "Nope", Inbound: "cf"}),
		withAttach(Attach{Node: "J", Inbound: "bad/inbound"}),
		withAttach(Attach{Node: "J", Inbound: "cf", Paths: []string{"BAD"}}),
		{Nodes: []Node{node}, Users: []User{{Name: "a", Token: u.Token, Attach: []Attach{{Node: "J", Inbound: "cf"}, {Node: "J", Inbound: "cf"}}}}},
		// two names that would become the same key name on the exits
		{Users: []User{u, func() User { x := mk(t, "a+"); return x }(), func() User { x := mk(t, "a@"); return x }()}},
		{Revoke: []Revoke{{Node: "J", Inbound: "cf", Name: "bad name"}}},
	}
	for i, f := range bad {
		if f.Validate() == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	ok := withAttach(Attach{Node: "J", Inbound: "cf", Paths: []string{"p1"}})
	if err := ok.Validate(); err != nil {
		t.Errorf("a valid file was refused: %v", err)
	}
}

func TestKeyName(t *testing.T) {
	for in, want := range map[string]string{"ali": "ali", "a+b@c": "a-b-c", "x.y_z-1": "x.y_z-1"} {
		if got := KeyName(in); got != want {
			t.Errorf("KeyName(%q) = %q, want %q", in, got, want)
		}
	}
	if len(KeyName(string(make([]byte, 64)))) != 32 {
		t.Error("a key name is at most 32 characters")
	}
}

func TestOldFileIsReadAndBackedUp(t *testing.T) {
	p := filepath.Join(t.TempDir(), "users.json")
	old := `{"users":[{"name":"hamid","token":"` + mk(t, "x").Token + `","upstreams":["https://panel.example.org/sub/x"],"xui_sub_id":"q","enabled":true,"created":"2026-12-03T08:00:00Z","usage":[{"exit":"a","up":1,"down":2,"updated":1}]}]}`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Read(p)
	if err != nil || len(f.Users) != 1 || f.Users[0].Name != "hamid" || !f.Users[0].Enabled {
		t.Fatalf("a 0.2 file must still be read: %v %+v", err, f)
	}
	if err := Update(p, func(f *File) error { f.Users[0].Title = "x"; return nil }); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p + ".bak-0.2")
	if err != nil || string(b) != old {
		t.Errorf("the 0.2 file must be kept next to the new one: %v", err)
	}
	nb, _ := os.ReadFile(p)
	if !strings.Contains(string(nb), `"version": 2`) || strings.Contains(string(nb), "upstreams") || strings.Contains(string(nb), "xui_sub_id") {
		t.Errorf("the new file must drop the old keys: %s", nb)
	}
	// a second write must not touch the backup
	if err := Update(p, func(f *File) error { f.Users[0].Title = "y"; return nil }); err != nil {
		t.Fatal(err)
	}
	if b2, _ := os.ReadFile(p + ".bak-0.2"); string(b2) != old {
		t.Error("the backup was overwritten")
	}
}

func TestRevokeQueueAndUsedBytes(t *testing.T) {
	var f File
	f.AddRevoke("J", "cf", "ali", 1)
	f.AddRevoke("J", "cf", "ali", 2)
	if len(f.Revoke) != 1 {
		t.Error("the same key is queued once")
	}
	u := User{Attach: []Attach{{Up: 1, Down: 2}, {Up: 10, Down: 20}}}
	if up, down := u.UsedBytes(); up != 11 || down != 22 {
		t.Error(up, down)
	}
}

func TestCheckNewNameRefusesWhatHstunCtlWouldReadAsACommand(t *testing.T) {
	for _, bad := range []string{"version", "restart", "Update", "uninstall", "exit", "help", "status", "list", "add", "-foo", "--help", ".hidden", "_x", "@bob", "a b", "", "+x"} {
		if err := CheckNewName(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	for _, good := range []string{"alice", "hamid", "momo", "a1", "x.y_z-1", "bob@example", "user2", "versions", "restart2"} {
		if err := CheckNewName(good); err != nil {
			t.Errorf("%q must be accepted: %v", good, err)
		}
	}
	// the key name is checked as well: "ver+sion" is fine, but a name that becomes a command word is not
	if err := CheckNewName("List"); err == nil {
		t.Error("the check is case-insensitive")
	}
	for _, bad := range []string{"version", "-x", ".x", "a b", "", strings.Repeat("a", 33), "a/b", "a@b"} {
		if SafeKeyName(bad) {
			t.Errorf("key name %q must be refused", bad)
		}
	}
	for _, good := range []string{"hamid", "momo", "a-b.c_d", strings.Repeat("a", 32)} {
		if !SafeKeyName(good) {
			t.Errorf("key name %q must be accepted", good)
		}
	}
}

func TestValidateChecksNodeAddressesAndTexts(t *testing.T) {
	u := mk(t, "a")
	node := Node{Name: "J", Addr: "h:1", Token: "t", SPKI: "s", Enabled: true}
	bad := []File{
		{Nodes: []Node{{Name: "J", Addr: "no-port", Token: "t", SPKI: "s"}}},
		{Nodes: []Node{{Name: "J", Addr: ":1", Token: "t", SPKI: "s"}}},
		{Nodes: []Node{{Name: "J", Addr: "h:1", Token: strings.Repeat("t", 300), SPKI: "s"}}},
		{Nodes: []Node{{Name: "J", Addr: "h:1", Token: "t t", SPKI: "s"}}},
		{Nodes: []Node{node}, Users: []User{{Name: "a", Token: u.Token, Title: "x\ny"}}},
		{Nodes: []Node{node}, Users: []User{{Name: "a", Token: u.Token, Note: strings.Repeat("n", 2000)}}},
		{Nodes: []Node{node}, Users: []User{{Name: "a", Token: u.Token, Interval: 100000}}},
	}
	for i, f := range bad {
		if f.Validate() == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	good := File{Nodes: []Node{node, {Name: "K", Addr: "[fd7a::1]:18490", Token: "t", SPKI: "s"}}, Users: []User{u}}
	if err := good.Validate(); err != nil {
		t.Errorf("%v", err)
	}
}

func TestDropRevoke(t *testing.T) {
	var f File
	f.AddRevoke("J", "cf", "a", 1)
	f.AddRevoke("J", "cf", "b", 1)
	f.DropRevoke("J", "cf", "a")
	if len(f.Revoke) != 1 || f.Revoke[0].Name != "b" {
		t.Errorf("%+v", f.Revoke)
	}
}
