package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUserTokenRoundTripAndDerivation(t *testing.T) {
	exp := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	tok, err := NewUserToken(exp, 25)
	if err != nil {
		t.Fatal(err)
	}
	b := tok.Bytes()
	if !IsUserToken(b[:]) || IsUserToken([]byte("plain-name\x00\x00\x00\x00\x00\x00")) {
		t.Fatal("IsUserToken")
	}
	back, err := ParseUserTokenHex(tok.Hex())
	if err != nil || back != tok || int64(back.Expires) != exp.Unix() || back.Mbit != 25 {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	m1, _ := Generate()
	m2, _ := Generate()
	k1 := UserKey(m1, tok)
	if len(k1) != KeyLen || string(k1) == string(UserKey(m2, tok)) {
		t.Fatal("derivation must depend on the master")
	}
	other := tok
	other.Mbit = 26
	if string(UserKey(m1, other)) == string(k1) {
		t.Fatal("a changed limit must derive another key")
	}
	bad := b
	bad[1] = 9
	if _, err := ParseUserToken(bad[:]); err == nil {
		t.Fatal("an unknown token version was accepted")
	}
}

func TestUsersExpiryRevocationAndMasters(t *testing.T) {
	dir := t.TempDir()
	revoked := filepath.Join(dir, "revoked")
	old, _ := Generate()
	cur, _ := Generate()
	if err := os.WriteFile(revoked, []byte("# revoked user ids\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u, err := NewUsers([][]byte{cur, old}, revoked) // an empty list: nobody revoked
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	u.now = func() time.Time { return now }
	tok, _ := NewUserToken(now.Add(time.Hour), 0)
	b := tok.Bytes()
	for _, m := range [][]byte{cur, old} {
		k, got, err := u.Key(KeyID(UserKey(m, tok)), b[:])
		if err != nil || string(k) != string(UserKey(m, tok)) || got != tok {
			t.Fatalf("key from either master: %v", err)
		}
	}
	stranger, _ := Generate()
	if _, _, err := u.Key(KeyID(UserKey(stranger, tok)), b[:]); err == nil {
		t.Fatal("a key from an unknown master was accepted")
	}
	// expiry
	now = now.Add(2 * time.Hour)
	if _, _, err := u.Key(KeyID(UserKey(cur, tok)), b[:]); err != ErrUserExpired {
		t.Fatalf("expired: %v", err)
	}
	// revocation, picked up when the file changes
	now = time.Now()
	forever, _ := NewUserToken(time.Time{}, 0)
	fb := forever.Bytes()
	id := KeyID(UserKey(cur, forever))
	if _, _, err := u.Key(id, fb[:]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(revoked, []byte("# revoked users\n"+forever.IDHex()+" friend's phone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second) // past the reload throttle
	if _, _, err := u.Key(id, fb[:]); err != ErrUserRevoked {
		t.Fatalf("revoked: %v", err)
	}
	if err := os.WriteFile(revoked, []byte("not-an-id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	_ = os.Chtimes(revoked, future, future)
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(id, fb[:]); err != ErrUserRevoked {
		t.Fatalf("a broken list must keep the last good one: %v", err)
	}
	if _, err := NewUsers([][]byte{cur}, revoked); err == nil {
		t.Fatal("a broken list was accepted at start")
	}
}

// Revocation fails closed (audit F2-04): a configured list that is missing or
// unreadable refuses every user key, at start and after a good load, until the
// file is back; one that does not parse keeps the last good list.
func TestRevocationListFailsClosed(t *testing.T) {
	dir := t.TempDir()
	revoked := filepath.Join(dir, "revoked")
	m, _ := Generate()
	tok, _ := NewUserToken(time.Time{}, 0)
	other, _ := NewUserToken(time.Time{}, 0)
	b, ob := tok.Bytes(), other.Bytes()
	id, oid := KeyID(UserKey(m, tok)), KeyID(UserKey(m, other))

	// missing at start: the server starts, user keys are refused
	u, err := NewUsers([][]byte{m}, revoked)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	u.now = func() time.Time { return now }
	var events []bool
	u.OnChange = func(err error, refusing bool) { events = append(events, refusing) }
	if _, _, err := u.Key(id, b[:]); err != ErrRevocationUnavailable {
		t.Fatalf("missing list at start: %v, want refusal", err)
	}
	if u.Problem() == nil {
		t.Fatal("Problem() is nil with a missing list")
	}
	// the file appears (the user is revoked in it)
	if err := os.WriteFile(revoked, []byte(tok.IDHex()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(id, b[:]); err != ErrUserRevoked {
		t.Fatalf("revoked: %v", err)
	}
	if _, _, err := u.Key(oid, ob[:]); err != nil {
		t.Fatalf("not revoked: %v", err)
	}
	// removed after a good load (a careless edit, a restore without it): everyone refused
	if err := os.Rename(revoked, revoked+".bak"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(id, b[:]); err != ErrUserRevoked {
		t.Fatalf("revoked user with the list gone: %v", err)
	}
	if _, _, err := u.Key(oid, ob[:]); err != ErrRevocationUnavailable {
		t.Fatalf("list gone: %v, want refusal", err)
	}
	// back with the same modification time (mv back): accepted again
	if err := os.Rename(revoked+".bak", revoked); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(oid, ob[:]); err != nil {
		t.Fatalf("list back: %v", err)
	}
	// unreadable (a directory in its place): refused
	if err := os.Rename(revoked, revoked+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(revoked, 0o700); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(oid, ob[:]); err != ErrRevocationUnavailable {
		t.Fatalf("unreadable list: %v, want refusal", err)
	}
	_ = os.Remove(revoked)
	_ = os.Rename(revoked+".bak", revoked)
	now = now.Add(3 * time.Second)
	if _, _, err := u.Key(oid, ob[:]); err != nil {
		t.Fatalf("list back again: %v", err)
	}
	want := []bool{false, true, false, true, false}
	if len(events) != len(want) {
		t.Fatalf("OnChange events %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("OnChange events %v, want %v", events, want)
		}
	}
}

func TestKeyringLookup(t *testing.T) {
	static, _ := Generate()
	kr, _ := NewKeyring(static)
	if k, u, err := kr.Lookup(KeyID(static), []byte("entry-1")); err != nil || u != nil || string(k) != string(static) {
		t.Fatal("static key")
	}
	tok, _ := NewUserToken(time.Time{}, 0)
	b := tok.Bytes()
	m, _ := Generate()
	if _, _, err := kr.Lookup(KeyID(UserKey(m, tok)), b[:]); err == nil {
		t.Fatal("a user key was accepted with users off")
	}
	kr.Users, _ = NewUsers([][]byte{m}, "")
	if k, u, err := kr.Lookup(KeyID(UserKey(m, tok)), b[:]); err != nil || u == nil || string(k) != string(UserKey(m, tok)) {
		t.Fatalf("user key: %v", err)
	}
}
