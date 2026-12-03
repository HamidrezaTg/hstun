package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/config"
)

// A user over its data quota is cut off within seconds, new sessions are
// refused like an expired key, and a reset (users.tsv) lets it back in. Another
// user without a quota is not affected.
func TestUserOverQuotaIsCutOff(t *testing.T) {
	master := filepath.Join(t.TempDir(), "master")
	m, _ := auth.Generate()
	if err := auth.WriteKeyFile(master, m); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	revoked := filepath.Join(dir, "revoked")
	_ = os.WriteFile(revoked, []byte("# revoked\n"), 0o600)
	tok, _ := auth.NewUserToken(time.Time{}, 0)
	other, _ := auth.NewUserToken(time.Time{}, 0)
	usersFile := filepath.Join(dir, "users.tsv")
	writeUsers := func(resetMark int64) {
		row := fmt.Sprintf("%s\tali\tc\te\t0\t200000\tdaily\t-\t-\t%s\n%s\tfree\tc\te\t0\t-\t-\t-\t-\t-\n",
			tok.IDHex(), dashInt(resetMark), other.IDHex())
		if err := os.WriteFile(usersFile, []byte(row), 0o600); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(time.Duration(resetMark+1) * time.Second) // a changed mtime on coarse file systems
		_ = os.Chtimes(usersFile, future, future)
	}
	writeUsers(0)
	state := filepath.Join(dir, "usage.json")
	e := startServerOpt(t, []string{"ws", "http"}, func(c *config.ServerFile) {
		c.Server.UserMasterFiles = []string{master}
		c.Server.UsersRevokedFile = revoked
		c.Server.UsersFile = usersFile
		c.Server.UsageFile = state
	})

	e.startUser(t, "ws", auth.UserKey(m, tok), tok)
	waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() == 1 })
	if err := roundTrip(e.fwd, 128<<10); err != nil { // about 256 kB on the wire, over the 200 kB quota
		t.Fatalf("traffic before the quota is used up: %v", err)
	}
	waitFor(t, 15*time.Second, func() bool { return e.srv.Sessions() == 0 })

	var rep = e.srv.Usage().Report()
	var got bool
	for _, r := range rep {
		if r.ID == tok.IDHex() {
			got = true
			if !r.OverQuota || r.Total < 200000 || r.Name != "ali" {
				t.Fatalf("report: %+v", r)
			}
		}
	}
	if !got {
		t.Fatalf("no usage for the user: %+v", rep)
	}

	// refused while over quota (the sweep and every handshake ask)
	before := e.srv.HandshakeFailures()
	e.startUser(t, "http", auth.UserKey(m, tok), tok)
	waitFor(t, 10*time.Second, func() bool { return e.srv.HandshakeFailures() > before })
	time.Sleep(time.Second)
	if e.srv.Sessions() != 0 {
		t.Fatal("a user over quota got a session")
	}

	// a user without a quota is unaffected
	e.startUser(t, "ws", auth.UserKey(m, other), other)
	waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() == 1 })
	if err := roundTrip(e.fwd, 64<<10); err != nil {
		t.Fatalf("user without a quota: %v", err)
	}

	// a reset mark in users.tsv lets the first user back in (the client keeps retrying)
	writeUsers(time.Now().Unix())
	waitFor(t, 30*time.Second, func() bool { return e.srv.Sessions() == 2 })

	// the counters reach the state file
	if err := e.srv.Usage().Save(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(state); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", st, err)
	}
}

func dashInt(v int64) string {
	if v == 0 {
		return "-"
	}
	return strconv.FormatInt(v, 10)
}
