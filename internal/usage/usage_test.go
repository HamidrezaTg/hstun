package usage

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const uid = "0123456789ab"

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func writeUsers(t *testing.T, dir string, lines ...string) string {
	t.Helper()
	p := filepath.Join(dir, "users.tsv")
	b := ""
	for _, l := range lines {
		b += l + "\n"
	}
	if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseUsersOldAndNewColumns(t *testing.T) {
	p := writeUsers(t, t.TempDir(),
		"# comment",
		uid+"\tali\t2026-01-01T00:00:00Z\t2027-01-01T00:00:00Z\t20",
		"aaaaaaaaaaaa\tbob\tc\te\t0\t50000000000\tmonthly\t2026-03-15\t1800000000\t1700000000",
		"bbbbbbbbbbbb\tcy\tc\te\t0\t-\t-\t-\t0\t-",
		"short\tbad")
	m, err := ParseUsers(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 3 {
		t.Fatalf("want 3 users, got %d", len(m))
	}
	if a := m[uid]; a.Name != "ali" || a.Quota != 0 || a.Period != "" || a.ExpiresSet {
		t.Fatalf("old row: %+v", a)
	}
	b := m["aaaaaaaaaaaa"]
	if b.Quota != 50e9 || b.Period != "monthly" || b.Anchor.Day() != 15 || !b.ExpiresSet || b.Expires != 1800000000 || b.ResetMark != 1700000000 {
		t.Fatalf("new row: %+v", b)
	}
	if c := m["bbbbbbbbbbbb"]; !c.ExpiresSet || c.Expires != 0 || c.Quota != 0 {
		t.Fatalf("explicit never: %+v", c)
	}
}

func TestWindows(t *testing.T) {
	cases := []struct {
		period, anchor, now, start, end string
	}{
		{"daily", "", "2026-12-02 15:30", "2026-12-02 00:00", "2026-12-03 00:00"},
		{"monthly", "", "2026-12-02 15:30", "2026-12-01 00:00", "2027-01-01 00:00"},
		{"monthly", "2026-01-15", "2026-12-02 15:30", "2026-11-15 00:00", "2026-12-15 00:00"},
		{"monthly", "2026-01-15", "2026-12-15 00:00", "2026-12-15 00:00", "2027-01-15 00:00"},
		{"monthly", "2026-01-31", "2026-03-05 00:00", "2026-02-28 00:00", "2026-03-31 00:00"},
		{"monthly", "2026-01-31", "2026-03-01 00:00", "2026-02-28 00:00", "2026-03-31 00:00"},
		{"monthly", "2026-01-10", "2026-01-05 00:00", "2025-12-10 00:00", "2026-01-10 00:00"},
		{"weekly", "2026-11-25", "2026-12-02 15:30", "2026-12-02 00:00", "2026-12-09 00:00"},
		{"weekly", "2026-11-25", "2026-12-01 23:59", "2026-11-25 00:00", "2026-12-02 00:00"},
		{"weekly", "2026-11-25", "2026-11-20 10:00", "2026-11-18 00:00", "2026-11-25 00:00"},
	}
	for _, c := range cases {
		var a time.Time
		if c.anchor != "" {
			a = at(c.anchor + " 00:00")
		}
		s, e := Window(c.period, a, at(c.now))
		if !s.Equal(at(c.start)) || !e.Equal(at(c.end)) {
			t.Errorf("%s anchor %q now %s: got [%s, %s) want [%s, %s)", c.period, c.anchor, c.now, s.Format("2006-01-02 15:04"), e.Format("2006-01-02 15:04"), c.start, c.end)
		}
	}
	if s, e := Window("", time.Time{}, time.Now()); !s.IsZero() || !e.IsZero() {
		t.Error("no period must have no window")
	}
}

func newMeter(t *testing.T, users string, state string, now *time.Time) *Meter {
	t.Helper()
	m, err := New(NewPolicies(users), state)
	if err != nil {
		t.Fatal(err)
	}
	m.SetClock(func() time.Time { return *now })
	return m
}

func TestCountingAndTally(t *testing.T) {
	now := at("2026-12-02 10:00")
	m := newMeter(t, "", "", &now)
	a, b := net.Pipe()
	ta := m.Session("u"+uid, "ws", ":443")
	wa := Wrap(a, ta)
	go func() { _, _ = b.Write(make([]byte, 700)); buf := make([]byte, 300); _, _ = b.Read(buf) }()
	buf := make([]byte, 700)
	if _, err := readFull(wa, buf); err != nil {
		t.Fatal(err)
	}
	if _, err := wa.Write(make([]byte, 300)); err != nil {
		t.Fatal(err)
	}
	rep := m.Report()
	if len(rep) != 1 || rep[0].Up != 700 || rep[0].Down != 300 || rep[0].Total != 1000 || rep[0].Sessions != 1 {
		t.Fatalf("report: %+v", rep)
	}
	if rep[0].ByCarrier["ws"].Up != 700 || rep[0].ByListener[":443"].Down != 300 {
		t.Fatalf("breakdown: %+v", rep[0])
	}
	_ = wa.Close()
	_ = wa.Close() // closing twice counts once
	if m.Report()[0].Sessions != 0 {
		t.Fatal("session still counted after close")
	}
	_ = b.Close()
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		k, err := c.Read(b[n:])
		n += k
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "usage.json")
	now := at("2026-12-02 10:00")
	m := newMeter(t, "", state, &now)
	tl := m.Session("u"+uid, "http", ":443")
	tl.Add(111, 222)
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(state)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("state file: %v %v", st, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".usage-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
	m2 := newMeter(t, "", state, &now)
	r := m2.Report()
	if len(r) != 1 || r[0].LifetimeUp != 111 || r[0].LifetimeDn != 222 || r[0].ByCarrier["http"].Down != 222 {
		t.Fatalf("after restart: %+v", r)
	}
	// a corrupt file is kept aside and counting starts again
	if err := os.WriteFile(state, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m3, err := New(NewPolicies(""), state)
	if err == nil || m3 == nil {
		t.Fatal("a corrupt state file must be reported with a usable meter")
	}
	if _, err := os.Stat(state + ".bad"); err != nil {
		t.Fatal("corrupt file was not kept:", err)
	}
}

func TestQuotaAndReset(t *testing.T) {
	dir := t.TempDir()
	users := writeUsers(t, dir, uid+"\tali\tc\te\t0\t1000\tmonthly\t2026-01-15\t-\t-")
	now := at("2026-12-02 10:00")
	m := newMeter(t, users, "", &now)
	if err := m.Check(uid); err != nil {
		t.Fatal(err)
	}
	tl := m.Session("u"+uid, "ws", ":443")
	tl.Add(400, 500)
	if err := m.Check(uid); err != nil {
		t.Fatalf("900 of 1000 bytes must pass: %v", err)
	}
	tl.Add(0, 100)
	if err := m.Check(uid); err != ErrOverQuota {
		t.Fatalf("1000 of 1000 bytes must be refused, got %v", err)
	}
	// still over quota later in the same period
	now = at("2026-12-14 23:59")
	if err := m.Check(uid); err != ErrOverQuota {
		t.Fatalf("same period: %v", err)
	}
	// the period rolls over on the 15th
	now = at("2026-12-15 00:00")
	if err := m.Check(uid); err != nil {
		t.Fatalf("after the reset: %v", err)
	}
	r := m.Report()[0]
	if r.Total != 0 || r.LifetimeUp != 400 || r.LifetimeDn != 600 || r.OverQuota {
		t.Fatalf("after the reset: %+v", r)
	}
	if time.Unix(r.PeriodStart, 0).UTC().Format("2006-01-02") != "2026-12-15" || time.Unix(r.PeriodEnd, 0).UTC().Format("2006-01-02") != "2027-01-15" {
		t.Fatalf("period: %d %d", r.PeriodStart, r.PeriodEnd)
	}
	// a manual reset (users.tsv gains a reset mark) clears the period counters at once
	tl.Add(2000, 0)
	if m.Check(uid) != ErrOverQuota {
		t.Fatal("over quota again")
	}
	now = at("2026-12-16 08:00")
	writeUsers(t, dir, uid+"\tali\tc\te\t0\t1000\tmonthly\t2026-01-15\t-\t"+itoa(now.Unix()))
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(users, future, future)
	m.pol.mu.Lock()
	m.pol.last = time.Time{}
	m.pol.mu.Unlock()
	if err := m.Check(uid); err != nil {
		t.Fatalf("after reset-usage: %v", err)
	}
	if r := m.Report()[0]; r.Total != 0 || r.PeriodStart != now.Unix() {
		t.Fatalf("reset-usage: %+v", r)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestNoQuotaNeverRefuses(t *testing.T) {
	users := writeUsers(t, t.TempDir(), uid+"\tali\tc\te\t0")
	now := at("2026-12-02 10:00")
	m := newMeter(t, users, "", &now)
	m.Session("u"+uid, "ws", "x").Add(1<<40, 1<<40)
	if err := m.Check(uid); err != nil {
		t.Fatal(err)
	}
	if err := m.Check("ffffffffffff"); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaWithoutPeriodCountsUntilReset(t *testing.T) {
	dir := t.TempDir()
	users := writeUsers(t, dir, uid+"\tali\tc\te\t0\t100\t-\t-\t-\t-")
	now := at("2026-12-02 10:00")
	m := newMeter(t, users, "", &now)
	m.Session("u"+uid, "ws", "x").Add(60, 60)
	now = at("2027-06-01 00:00")
	if m.Check(uid) != ErrOverQuota {
		t.Fatal("a quota without a reset period never resets by itself")
	}
}

func TestExpiryOverride(t *testing.T) {
	users := writeUsers(t, t.TempDir(), uid+"\tali\tc\te\t0\t-\t-\t-\t1800000000\t-")
	now := at("2026-12-02 10:00")
	m := newMeter(t, users, "", &now)
	if v, ok := m.ExpiryOverride(uid); !ok || v != 1800000000 {
		t.Fatal(v, ok)
	}
	if _, ok := m.ExpiryOverride("ffffffffffff"); ok {
		t.Fatal("no override expected")
	}
}

// A quota or expiry column that is not a number refuses the user; it must not read as "no quota, no expiry override".
func TestBadPolicyColumnRefusesTheUser(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "users.tsv")
	rows := "aaaaaaaaaaaa\tgood\t2026-01-01\t0\t0\t1000\n" +
		"bbbbbbbbbbbb\ttypo-quota\t2026-01-01\t0\t0\t10GB\n" +
		"cccccccccccc\ttypo-expiry\t2026-01-01\t0\t0\t-\t-\t-\ttomorrow\n"
	if err := os.WriteFile(path, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(NewPolicies(path), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Check("aaaaaaaaaaaa"); err != nil {
		t.Fatalf("a good row: %v", err)
	}
	for _, id := range []string{"bbbbbbbbbbbb", "cccccccccccc"} {
		if err := m.Check(id); !errors.Is(err, ErrPolicyInvalid) {
			t.Fatalf("%s: want ErrPolicyInvalid, got %v", id, err)
		}
	}
}

// A users file that exists but cannot be read refuses users (the quotas could not be enforced); a file that does not exist yet does not.
func TestUnreadablePolicyFileFailsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "users.tsv")
	if err := os.WriteFile(path, []byte("aaaaaaaaaaaa\tgood\t2026-01-01\t0\t0\t1000\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	pol := NewPolicies(path)
	m, _ := New(pol, "")
	if err := m.Check("aaaaaaaaaaaa"); !errors.Is(err, ErrPolicyUnavailable) {
		t.Fatalf("want ErrPolicyUnavailable, got %v", err)
	}
	missing := NewPolicies(filepath.Join(dir, "none.tsv"))
	if !missing.Missing() {
		t.Fatal("a configured file that does not exist must be reported")
	}
	m2, _ := New(missing, "")
	if err := m2.Check("aaaaaaaaaaaa"); err != nil {
		t.Fatalf("a file that does not exist yet must not refuse users: %v", err)
	}
	// once it was read, a later read error keeps the last good list
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	pol2 := NewPolicies(path)
	m3, _ := New(pol2, "")
	if err := m3.Check("aaaaaaaaaaaa"); err != nil {
		t.Fatalf("a readable file: %v", err)
	}
	_ = os.Chmod(path, 0o000)
	pol2.mu.Lock()
	pol2.last = time.Time{}
	pol2.mu.Unlock()
	if err := m3.Check("aaaaaaaaaaaa"); err != nil {
		t.Fatalf("the last good list must stay in use: %v", err)
	}
}
