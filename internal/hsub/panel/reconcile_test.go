package panel

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/users"
)

type env struct {
	t     *testing.T
	path  string
	now   time.Time
	nodes map[string]*fakeNode
	r     *Reconciler
}

func newEnv(t *testing.T, nodes map[string]*fakeNode) *env {
	e := &env{t: t, path: filepath.Join(t.TempDir(), "users.json"), now: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), nodes: nodes}
	f := &users.File{}
	for name := range nodes {
		f.Nodes = append(f.Nodes, users.Node{Name: name, Addr: name + ".example:1", Token: "t", SPKI: "s", Enabled: true, Added: e.now})
	}
	e.write(f)
	e.r = New(e.path, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.r.Now = func() time.Time { return e.now }
	e.r.NewNode = func(n users.Node) NodeAPI { return e.nodes[n.Name] }
	return e
}

func (e *env) write(f *users.File) {
	e.t.Helper()
	if err := users.Write(e.path, f); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) edit(fn func(*users.File)) {
	e.t.Helper()
	if err := users.Update(e.path, func(f *users.File) error { fn(f); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) tick() {
	e.t.Helper()
	if err := e.r.Tick(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) user(name string) users.User {
	e.t.Helper()
	f, err := users.Read(e.path)
	if err != nil {
		e.t.Fatal(err)
	}
	u := f.Find(name)
	if u == nil {
		e.t.Fatalf("no user %s", name)
	}
	return *u
}

func (e *env) addUser(name string, mut func(*users.User), attach ...users.Attach) {
	e.edit(func(f *users.File) {
		tok, _ := users.NewToken()
		u := users.User{Name: name, Token: tok, Enabled: true, Created: e.now, Attach: attach}
		if mut != nil {
			mut(&u)
		}
		f.Users = append(f.Users, u)
	})
}

func att(node, in string) users.Attach { return users.Attach{Node: node, Inbound: in} }

func TestAttachCreatesKeyAndCachesLines(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", func(u *users.User) { u.Expire = time.Date(2027, 1, 10, 15, 0, 0, 0, time.UTC).Unix() }, att("Jery", "cf"))
	e.tick()
	k := jery.key("cf", "ali")
	if k == nil || k.Expires != "2027-01-11T00:00:00Z" {
		t.Fatalf("key: %+v (the key must live to the end of the last day)", k)
	}
	u := e.user("ali")
	a := u.Attach[0]
	if a.State != "ok" || a.KeyID != k.ID || len(a.Lines) != 1 || a.Err != "" {
		t.Fatalf("attach: %+v", a)
	}
	if a.Lines[0].Name != "Jery · ws" {
		t.Errorf("label: %+v", a.Lines)
	}
	// a second pass with nothing new changes nothing and does not fetch the lines again
	e.tick()
	if jery.count("lines") != 1 || jery.count("add") != 1 {
		t.Errorf("calls: %v", jery.calls)
	}
}

func TestNoWriteWhenNothingChanged(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	before, _ := os.Stat(e.path)
	time.Sleep(20 * time.Millisecond)
	e.now = e.now.Add(30 * time.Second)
	e.tick()
	after, _ := os.Stat(e.path)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the file was rewritten although nothing changed")
	}
}

func TestOnlyAttachedInboundGetsAKey(t *testing.T) {
	jery, hel := newFakeNode("cf"), newFakeNode("app", "default")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery, "Helsinki": hel})
	e.addUser("jonly", nil, att("Jery", "cf"))
	e.addUser("both", nil, att("Jery", "cf"), att("Helsinki", "app"))
	e.tick()
	if hel.key("app", "jonly") != nil || hel.key("default", "jonly") != nil {
		t.Error("jonly must have no key on Helsinki")
	}
	if jery.key("cf", "jonly") == nil || jery.key("cf", "both") == nil || hel.key("app", "both") == nil || hel.key("default", "both") != nil {
		t.Error("keys are only on the attached inbounds")
	}
}

func TestTwoInboundsOnOneNodeGetDistinctLabels(t *testing.T) {
	hel := newFakeNode("app", "default")
	e := newEnv(t, map[string]*fakeNode{"Helsinki": hel})
	e.addUser("ali", nil, att("Helsinki", "app"), att("Helsinki", "default"))
	e.tick()
	u := e.user("ali")
	if u.Attach[0].Lines[0].Name == u.Attach[1].Lines[0].Name {
		t.Errorf("two inbounds of one node need different names: %q", u.Attach[0].Lines[0].Name)
	}
}

func TestTotalQuotaCutsAndResetRestores(t *testing.T) {
	jery, hel := newFakeNode("cf"), newFakeNode("app")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery, "Helsinki": hel})
	e.addUser("ali", func(u *users.User) { u.Total = 1000; u.Reset = "monthly" }, att("Jery", "cf"), att("Helsinki", "app"))
	e.tick()
	// the traffic is spread over both exits: neither passes 1000 alone, together they do
	jery.setUsage("cf", "ali", 300, 300)
	hel.setUsage("app", "ali", 200, 250)
	e.tick()
	u := e.user("ali")
	if !u.Over || u.Attach[0].State != "cut" || u.Attach[1].State != "cut" {
		t.Fatalf("a total over the quota must cut both exits: %+v", u)
	}
	if k := jery.key("cf", "ali"); k.Quota != 600 || !k.OverQuota {
		t.Errorf("Jery key: %+v (quota is set to what it used, so the exit refuses it)", k)
	}
	if k := hel.key("app", "ali"); k.Quota != 450 || !k.OverQuota {
		t.Errorf("Helsinki key: %+v", k)
	}
	// the period ends: usage is zeroed on both exits and the limit is lifted
	e.now = time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC)
	e.tick()
	e.tick() // the second pass lifts the cut once the usage is zero
	u = e.user("ali")
	if u.Over || u.Attach[0].State != "ok" || u.Attach[1].State != "ok" || u.Attach[0].NeedReset {
		t.Fatalf("after the reset: %+v", u)
	}
	if k := jery.key("cf", "ali"); k.Quota != 0 || k.Up+k.Down != 0 {
		t.Errorf("Jery key after reset: %+v", k)
	}
	if u.NextReset != time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("next reset: %v", time.Unix(u.NextReset, 0).UTC())
	}
}

func TestFirstTickSetsTheResetSchedule(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", func(u *users.User) { u.Reset = "monthly"; u.ResetDay = 15 }, att("Jery", "cf"))
	e.tick()
	if got := e.user("ali").NextReset; got != time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("next reset %v", time.Unix(got, 0).UTC())
	}
}

func TestDisabledAndExpiredUsersAreCutNotRevoked(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.addUser("bob", func(u *users.User) { u.Expire = e.now.Add(time.Hour).Unix() }, att("Jery", "cf"))
	e.tick()
	e.edit(func(f *users.File) { f.Find("ali").Enabled = false })
	e.now = e.now.Add(2 * time.Hour)
	e.tick()
	for _, n := range []string{"ali", "bob"} {
		if k := jery.key("cf", n); k == nil || k.Quota == 0 {
			t.Errorf("%s: key %+v must stay but be cut", n, k)
		}
		if e.user(n).Attach[0].State != "cut" {
			t.Errorf("%s: %+v", n, e.user(n).Attach[0])
		}
	}
	e.edit(func(f *users.File) { f.Find("ali").Enabled = true })
	e.tick()
	if k := jery.key("cf", "ali"); k.Quota != 0 {
		t.Errorf("enabled again: %+v", k)
	}
	if jery.count("revoke") != 0 {
		t.Error("disabling must not revoke")
	}
}

func TestDetachRevokesAndRetriesWhenNodeIsDown(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	e.edit(func(f *users.File) {
		f.Find("ali").Attach = nil
		f.AddRevoke("Jery", "cf", "ali", e.now.Unix())
	})
	jery.down = errors.New("agent unreachable")
	e.tick()
	f, _ := users.Read(e.path)
	if len(f.Revoke) != 1 || jery.key("cf", "ali") == nil {
		t.Fatal("the revocation must wait while the node is down")
	}
	jery.down = nil
	e.tick()
	f, _ = users.Read(e.path)
	if len(f.Revoke) != 0 || jery.key("cf", "ali") != nil {
		t.Errorf("revoke list %v, key %+v", f.Revoke, jery.key("cf", "ali"))
	}
}

func TestNodeDownKeepsLinesAndShowsError(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	jery.down = errors.New("agent unreachable: connection refused")
	e.tick()
	a := e.user("ali").Attach[0]
	if a.State != "error" || a.Err == "" || len(a.Lines) != 1 {
		t.Errorf("%+v", a)
	}
	jery.down = nil
	e.tick()
	if a := e.user("ali").Attach[0]; a.State != "ok" || a.Err != "" {
		t.Errorf("after recovery: %+v", a)
	}
}

func TestExistingKeyIsAdoptedAndLimitsTakenOver(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	// momo already has a key with a 200 GB monthly quota on the exit
	_, _ = jery.AddUser(context.Background(), "cf", agentNew("momo", "2027-03-30"))
	q, m := int64(200_000_000_000), "monthly"
	_, _ = jery.PatchUser(context.Background(), "cf", "momo", agentPatch(&q, &m))
	e.addUser("momo", func(u *users.User) { u.Expire = time.Date(2027, 3, 29, 0, 0, 0, 0, time.UTC).Unix() }, att("Jery", "cf"))
	e.tick()
	if jery.count("add") != 1 {
		t.Errorf("an existing key must not be created again: %v", jery.calls)
	}
	if k := jery.key("cf", "momo"); k.Quota != 0 {
		t.Errorf("the panel owns the limit: %+v", k)
	}
}

func TestPathsAreAskedForOnlyWhenChosen(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	a := att("Jery", "cf")
	a.Paths = []string{"p1"}
	e.addUser("ali", nil, a)
	e.tick()
	found := false
	for _, c := range jery.calls {
		if c == "lines cf ali label=Jery paths=p1" {
			found = true
		}
	}
	if !found {
		t.Errorf("calls: %v", jery.calls)
	}
	// changing the paths fetches the lines again
	e.edit(func(f *users.File) { f.Find("ali").Attach[0].Paths = nil })
	e.tick()
	if jery.count("lines") != 2 {
		t.Errorf("calls: %v", jery.calls)
	}
}

func TestUnknownInboundIsAnError(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "nope"))
	e.tick()
	if a := e.user("ali").Attach[0]; a.State != "error" {
		t.Errorf("%+v", a)
	}
	if jery.count("add") != 0 {
		t.Error("nothing must be created on an unknown inbound")
	}
}

func TestNextResetAndExpiryDate(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	if got := time.Unix(NextReset(at, "monthly", 30, at), 0).UTC(); !got.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("day 30 is out of range, the 1st is used: %v", got)
	}
	if got := time.Unix(NextReset(at, "monthly", 5, at), 0).UTC(); !got.Equal(time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%v", got)
	}
	if got := time.Unix(NextReset(at, "daily", 0, at), 0).UTC(); !got.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%v", got)
	}
	if got := time.Unix(NextReset(at, "weekly", 0, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)), 0).UTC(); !got.Equal(time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("weekly from 2026-12-01: %v", got)
	}
	if NextReset(at, "none", 0, at) != 0 || NextReset(at, "", 0, at) != 0 {
		t.Error("no schedule")
	}
	if ExpiryDate(0) != "never" || ExpiryDate(time.Date(2027, 1, 10, 23, 59, 0, 0, time.UTC).Unix()) != "2027-01-11" {
		t.Error("expiry date")
	}
}

// ---- batch 1: edge cases found by the review ----

func TestUsageUnreadableKeepsTheLastNumbersAndDoesNotFlap(t *testing.T) {
	jery, hel := newFakeNode("cf"), newFakeNode("app")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery, "Helsinki": hel})
	e.addUser("ali", func(u *users.User) { u.Total = 1000 }, att("Jery", "cf"), att("Helsinki", "app"))
	e.tick()
	jery.setUsage("cf", "ali", 300, 300)
	hel.setUsage("app", "ali", 300, 300)
	e.tick()
	if !e.user("ali").Over {
		t.Fatal("1200 of 1000 must cut")
	}
	// the usage of one exit cannot be read for a pass: its last numbers count, nobody is un-cut by zeros
	jery.inbounds["cf"].usageErr = errors.New("usage is on but cannot be read")
	e.tick()
	u := e.user("ali")
	if !u.Over || u.Attach[0].State != "error" || u.Attach[0].Up != 300 || u.Attach[1].State != "cut" {
		t.Fatalf("a failed read must not free the user: %+v", u)
	}
	if k := hel.key("app", "ali"); k.Quota == 0 {
		t.Errorf("the healthy exit must stay cut: %+v", k)
	}
	jery.inbounds["cf"].usageErr = nil
	e.tick()
	if u := e.user("ali"); !u.Over || u.Attach[0].State != "cut" {
		t.Errorf("after the read works again: %+v", u)
	}
}

func TestCountingOffIsReportedAndTurnedOnOnce(t *testing.T) {
	jery := newFakeNode("cf")
	jery.inbounds["cf"].noCounting = true
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", func(u *users.User) { u.Total = 1000 }, att("Jery", "cf"))
	e.tick()
	a := e.user("ali").Attach[0]
	if a.Up != 0 || !strings.Contains(a.Err, "counting") {
		t.Fatalf("counting off must be said: %+v", a)
	}
	if jery.count("quota cf ali 0") != 1 {
		t.Errorf("one `user set` turns counting on: %v", jery.calls)
	}
	// still off a pass later (the fake does not turn it on): it is not tried again within the hour
	e.now = e.now.Add(time.Minute)
	e.tick()
	if jery.count("quota cf ali 0") != 1 {
		t.Errorf("counting must not be switched on every pass (it restarts the exit): %v", jery.calls)
	}
	// a user with no total quota does not need counting
	e2 := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e2.addUser("bob", nil, att("Jery", "cf"))
	before := jery.count("quota")
	e2.tick()
	if jery.count("quota") != before {
		t.Error("no total quota, no reason to switch counting on")
	}
}

func TestDetachThenAttachKeepsTheKey(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	id := jery.keyID("cf", "ali")
	e.edit(func(f *users.File) { // detach...
		f.Find("ali").Attach = nil
		f.AddRevoke("Jery", "cf", "ali", e.now.Unix())
	})
	e.edit(func(f *users.File) { // ...and attach again before a pass ran
		u := f.Find("ali")
		SetAttach(f, u, []users.Attach{att("Jery", "cf")}, e.now.Unix())
	})
	e.tick()
	if k := jery.key("cf", "ali"); k == nil || k.ID != id {
		t.Fatalf("the key must survive a detach and re-attach: %+v", k)
	}
	f, _ := users.Read(e.path)
	if len(f.Revoke) != 0 {
		t.Errorf("the stale revoke must be gone: %+v", f.Revoke)
	}
	// even a revoke left in the file by an old version does not kill a key that is attached
	e.edit(func(f *users.File) { f.AddRevoke("Jery", "cf", "ali", e.now.Unix()) })
	e.tick()
	if jery.key("cf", "ali") == nil || jery.count("revoke") != 0 {
		t.Errorf("a wanted key must not be revoked: %v", jery.calls)
	}
}

func TestDisabledNodeKeepsItsRevocations(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	e.edit(func(f *users.File) {
		f.Find("ali").Attach = nil
		f.AddRevoke("Jery", "cf", "ali", e.now.Unix())
		f.FindNode("Jery").Enabled = false
	})
	e.tick()
	f, _ := users.Read(e.path)
	if len(f.Revoke) != 1 || jery.key("cf", "ali") == nil {
		t.Fatalf("a disabled node keeps the revocation: %+v", f.Revoke)
	}
	e.edit(func(f *users.File) { f.FindNode("Jery").Enabled = true })
	e.tick()
	if jery.key("cf", "ali") != nil {
		t.Error("the key must be revoked when the node is back")
	}
}

func TestResetWhileOneNodeIsDownDoesNotHoldTheUserCut(t *testing.T) {
	jery, hel := newFakeNode("cf"), newFakeNode("app")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery, "Helsinki": hel})
	e.addUser("ali", func(u *users.User) { u.Total = 1000; u.Reset = "monthly" }, att("Jery", "cf"), att("Helsinki", "app"))
	e.tick()
	jery.setUsage("cf", "ali", 600, 600)
	e.tick()
	if !e.user("ali").Over {
		t.Fatal("must be over")
	}
	hel.down = errors.New("agent unreachable")
	e.now = time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC)
	e.tick() // the month ends; Helsinki cannot be reset, Jery can
	e.tick()
	u := e.user("ali")
	if u.Over || u.Attach[0].State != "ok" {
		t.Fatalf("Jery was reset: the stale numbers of the unreachable node must not keep the user cut: %+v", u)
	}
	hel.down = nil
	e.tick()
	if u := e.user("ali"); u.Attach[1].NeedReset || u.Attach[1].State != "ok" {
		t.Errorf("Helsinki is reset when it is back: %+v", u.Attach[1])
	}
}

func TestResetAskedDuringAPassIsKept(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	// a request that arrives while a pass is running: the file changes after the pass read it
	jery.onUsers = func() {
		e.edit(func(f *users.File) { f.Find("ali").Attach[0].NeedReset = true })
	}
	e.tick()
	jery.onUsers = nil
	if !e.user("ali").Attach[0].NeedReset {
		t.Fatal("a reset asked for during a pass must not be lost")
	}
	e.tick()
	if jery.count("reset-usage") != 1 || e.user("ali").Attach[0].NeedReset {
		t.Errorf("the next pass does it once: %v", jery.calls)
	}
}

func TestLinesAreFetchedAgainWhenThePathsOfTheInboundChange(t *testing.T) {
	jery := newFakeNode("cf")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"))
	e.tick()
	e.tick()
	if jery.count("lines") != 1 {
		t.Fatalf("lines fetched once: %v", jery.calls)
	}
	jery.inbounds["cf"].paths = append(jery.inbounds["cf"].paths, agent.Path{ID: "p2", Address: "y.example.org:443", TLS: "system", Carriers: []string{"ws"}})
	e.tick()
	if jery.count("lines") != 2 {
		t.Errorf("a new path on the inbound must refresh the lines: %v", jery.calls)
	}
}

func TestOneBadInboundDoesNotFreezeTheNode(t *testing.T) {
	jery := newFakeNode("cf", "app")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery})
	e.addUser("ali", nil, att("Jery", "cf"), att("Jery", "app"))
	e.tick()
	jery.inbounds["cf"].usageErr = errors.New("usage is on but cannot be read")
	e.addUser("bob", nil, att("Jery", "app")) // a new key on the healthy inbound is still made
	e.tick()
	if jery.key("app", "bob") == nil {
		t.Error("the healthy inbound of the node must keep working")
	}
	u := e.user("ali")
	if u.Attach[0].State != "error" || u.Attach[1].State != "ok" {
		t.Errorf("only the broken inbound is an error: %+v", u.Attach)
	}
}

func TestAnAgentCannotSendNumbersThatBreakTheTotal(t *testing.T) {
	jery, hel := newFakeNode("cf"), newFakeNode("app")
	e := newEnv(t, map[string]*fakeNode{"Jery": jery, "Helsinki": hel})
	e.addUser("ali", func(u *users.User) { u.Total = 1000 }, att("Jery", "cf"), att("Helsinki", "app"))
	e.tick()
	jery.setUsage("cf", "ali", 900, 400) // 1300: over
	hel.setUsage("app", "ali", -5_000_000_000, 0)
	e.tick()
	if u := e.user("ali"); !u.Over || u.Attach[1].Up != 0 {
		t.Fatalf("a negative counter must count as 0, not hide the other node's usage: %+v", u.Attach)
	}
	hel.setUsage("app", "ali", math.MaxInt64, math.MaxInt64)
	e.tick()
	u := e.user("ali")
	if !u.Over || u.Attach[1].Up > 1<<50 {
		t.Errorf("a huge counter is clamped: %+v", u.Attach[1])
	}
}

func TestAgentAnswersAreCapped(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/redirect") {
			http.Redirect(w, r, "http://127.0.0.1:1/internal", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"inbounds":[` + strings.Repeat(`{"id":"x"},`, 500000) + `{"id":"y"}]}`)) // far more than 1 MiB
	}))
	defer srv.Close()
	cert, _ := x509.ParseCertificate(srv.TLS.Certificates[0].Certificate[0])
	n := NewHTTPNode(users.Node{Name: "J", Addr: strings.TrimPrefix(srv.URL, "https://"), Token: "t", SPKI: agent.SPKIPin(cert), Enabled: true})
	if _, err := n.Inbounds(context.Background()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("an oversized answer must fail, not be cut: %v", err)
	}
	var out struct{}
	err := n.do(context.Background(), "GET", "/redirect", nil, &out)
	if err == nil {
		t.Error("a redirect from an agent must not be followed")
	}
}

func TestPathsSigChangesWithECH(t *testing.T) {
	base := []agent.Path{{ID: "cf", Address: "a.example:443", TLS: "system", Carriers: []string{"chunk"}}}
	withECH := []agent.Path{base[0]}
	withECH[0].ECH = "cloudflare"
	if pathsSig(base) == pathsSig(withECH) {
		t.Fatal("switching a path's ECH on must make the cached lines stale")
	}
	if pathsSig(base) != pathsSig([]agent.Path{base[0]}) {
		t.Fatal("same paths must give the same signature")
	}
}
