package auth

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Per-user keys for many users without one key file each.
//
// A user's key is HMAC-SHA256(master, "hstun-user-v1" || token), where the
// token is 16 bytes the client sends in the hello's name field:
//
//	[0]     0xFF (no text name starts with it)
//	[1]     1    (token version)
//	[2:8]   user id, random
//	[8:12]  expiry, Unix seconds, big endian (0 = never)
//	[12:14] speed limit in Mbit/s for this user (0 = the exit's default)
//	[14:16] zero
//
// The handshake proof covers the hello, so a changed token derives another
// key and fails: the id, the expiry and the limit are authenticated without
// a table on the exit. Revocation is a list of ids the exit re-reads when it changes.

const (
	TokenLen    = 16
	tokenMarker = 0xFF
	tokenV1     = 1
)

// ErrUserExpired and ErrUserRevoked are returned for a valid token that may no longer be used.
var (
	ErrUserExpired = errors.New("user key expired")
	ErrUserRevoked = errors.New("user key revoked")
)

// UserToken is the decoded token.
type UserToken struct {
	ID      [6]byte
	Expires uint32 // Unix seconds, 0 = never
	Mbit    uint16 // 0 = the exit's default
}

// NewUserToken makes a token with a fresh random id.
func NewUserToken(expires time.Time, mbit uint16) (UserToken, error) {
	var t UserToken
	k, err := Generate()
	if err != nil {
		return t, err
	}
	copy(t.ID[:], k)
	if !expires.IsZero() {
		if expires.Unix() <= 0 || expires.Unix() > 1<<32-1 {
			return t, errors.New("expiry out of range")
		}
		t.Expires = uint32(expires.Unix())
	}
	t.Mbit = mbit
	return t, nil
}

// Bytes is the 16-byte wire form.
func (t UserToken) Bytes() [TokenLen]byte {
	var b [TokenLen]byte
	b[0], b[1] = tokenMarker, tokenV1
	copy(b[2:8], t.ID[:])
	binary.BigEndian.PutUint32(b[8:12], t.Expires)
	binary.BigEndian.PutUint16(b[12:14], t.Mbit)
	return b
}

// Hex is the token as 32 hex characters (pair codes, configs).
func (t UserToken) Hex() string { b := t.Bytes(); return hex.EncodeToString(b[:]) }

// IDHex is the user id as 12 hex characters (lists, logs, revocation).
func (t UserToken) IDHex() string { return hex.EncodeToString(t.ID[:]) }

// IsUserToken reports whether a hello name field carries a token.
func IsUserToken(b []byte) bool { return len(b) == TokenLen && b[0] == tokenMarker }

// ParseUserToken decodes the wire form.
func ParseUserToken(b []byte) (UserToken, error) {
	var t UserToken
	if !IsUserToken(b) {
		return t, errors.New("not a user token")
	}
	if b[1] != tokenV1 || b[14] != 0 || b[15] != 0 {
		return t, errors.New("unknown user token version")
	}
	copy(t.ID[:], b[2:8])
	t.Expires = binary.BigEndian.Uint32(b[8:12])
	t.Mbit = binary.BigEndian.Uint16(b[12:14])
	return t, nil
}

// ParseUserTokenHex decodes the hex form.
func ParseUserTokenHex(s string) (UserToken, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return UserToken{}, errors.New("user token is not hex")
	}
	return ParseUserToken(b)
}

// UserKey derives the user's key from the master key.
func UserKey(master []byte, t UserToken) []byte {
	b := t.Bytes()
	return Mac(master, "hstun-user-v1", b[:])
}

// Users checks tokens on the exit: one or more master keys (two during a
// rotation) and the revocation list.
type Users struct {
	masters     [][]byte
	revokedPath string

	mu        sync.Mutex
	revoked   map[string]bool
	mtime     time.Time
	lastCheck time.Time
	now       func() time.Time
}

// NewUsers loads the revocation list (a missing file means nobody is revoked).
func NewUsers(masters [][]byte, revokedPath string) (*Users, error) {
	if len(masters) == 0 {
		return nil, errors.New("users: no master key")
	}
	u := &Users{masters: masters, revokedPath: revokedPath, revoked: map[string]bool{}, now: time.Now}
	if err := u.reload(true); err != nil {
		return nil, err
	}
	return u, nil
}

// reload re-reads the list when its modification time changed; without
// force it looks at most every two seconds.
func (u *Users) reload(force bool) error {
	if u.revokedPath == "" {
		return nil
	}
	now := u.now()
	if !force && now.Sub(u.lastCheck) < 2*time.Second {
		return nil
	}
	u.lastCheck = now
	st, err := os.Stat(u.revokedPath)
	if errors.Is(err, os.ErrNotExist) {
		u.revoked, u.mtime = map[string]bool{}, time.Time{}
		return nil
	}
	if err != nil {
		return err
	}
	if !force && st.ModTime().Equal(u.mtime) {
		return nil
	}
	f, err := os.Open(u.revokedPath)
	if err != nil {
		return err
	}
	defer f.Close()
	m := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexAny(line, "# \t"); i >= 0 {
			line = line[:i]
		}
		if line == "" {
			continue
		}
		if b, err := hex.DecodeString(line); err != nil || len(b) != 6 {
			return fmt.Errorf("%s: %q is not a 12-character user id", u.revokedPath, line)
		}
		m[strings.ToLower(line)] = true
	}
	if err := sc.Err(); err != nil {
		return err
	}
	u.revoked, u.mtime = m, st.ModTime()
	return nil
}

// Allowed reports whether a user may (still) connect; an unreadable list keeps the last good one.
func (u *Users) Allowed(t UserToken) error {
	if t.Expires != 0 && u.now().Unix() >= int64(t.Expires) {
		return ErrUserExpired
	}
	u.mu.Lock()
	_ = u.reload(false)
	rev := u.revoked[t.IDHex()]
	u.mu.Unlock()
	if rev {
		return ErrUserRevoked
	}
	return nil
}

// Key returns the key for a token whose key id matches one of the masters (the
// first one; see Keys).
func (u *Users) Key(id byte, tokenBytes []byte) ([]byte, UserToken, error) {
	ks, t, err := u.Keys(id, tokenBytes)
	if err != nil {
		return nil, t, err
	}
	return ks[0], t, nil
}

// Keys returns the key of every master whose derived key id matches. The key
// id is one byte, so during a rotation (two masters) both may match one token;
// the handshake proof then decides which key the client holds.
func (u *Users) Keys(id byte, tokenBytes []byte) ([][]byte, UserToken, error) {
	t, err := ParseUserToken(tokenBytes)
	if err != nil {
		return nil, t, err
	}
	var out [][]byte
	for _, m := range u.masters {
		if k := UserKey(m, t); KeyID(k) == id {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil, t, errors.New("no master key matches this user")
	}
	if err := u.Allowed(t); err != nil {
		return nil, t, err
	}
	return out, t, nil
}
