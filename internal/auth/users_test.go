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
	u, err := NewUsers([][]byte{cur, old}, revoked) // the list file does not exist yet: nobody revoked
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
