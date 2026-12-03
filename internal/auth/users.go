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
	// ErrRevocationUnavailable refuses every user key while a configured
	// revocation list is missing or unreadable: without it a revoked user
	// would be let in again.
	ErrRevocationUnavailable = errors.New("revocation list missing or unreadable: user keys refused")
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
	// broken is why the list cannot be read now (missing or unreadable); while
	// it is set every user key is refused (fail closed).
	broken error
	loaded bool // a list was read and parsed at least once
	// OnChange, when set, hears every change between a readable and a broken
	// list (err nil: readable again) and every list that does not parse;
	// refusing says whether user keys are refused now. It is called with the
	// lock held and must not call back into Users.
	OnChange func(err error, refusing bool)
	// Expiry, when set, may return an expiry (Unix seconds, 0 = never) that replaces
	// the one inside the user's key (hstun-ctl user set --expires).
	Expiry func(id string) (int64, bool)
	// Check, when set, may refuse a user for a reason outside the key (its data
	// quota is used up). It runs on every handshake and every sweep and must be quick.
	Check func(id string) error
}

// NewUsers loads the revocation list. A list that does not parse is an error;
// a missing or unreadable one is not, but user keys are refused until it can
// be read (Problem says why), so a lost file never lets revoked users back in.
// An empty path means no revocation list at all.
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

// Problem is why user keys are refused right now (the revocation list is
// missing or unreadable), or nil.
func (u *Users) Problem() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	_ = u.reload(false)
	return u.broken
}

func (u *Users) setBroken(err error) {
	changed := (err == nil) != (u.broken == nil)
	u.broken = err
	if changed && u.OnChange != nil {
		u.OnChange(err, err != nil)
	}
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
	if err != nil {
		// missing (a careless edit, a restore without it) or unreadable: keep the
		// last list but refuse every user key until the file is back
		u.setBroken(fmt.Errorf("%s: %w", u.revokedPath, err))
		return nil
	}
	if !force && u.broken == nil && st.ModTime().Equal(u.mtime) {
		return nil
	}
	m, err := readRevoked(u.revokedPath)
	var pe parseError
	switch {
	case errors.As(err, &pe) && force:
		return err // at start a list that does not parse is an error, as before
	case errors.As(err, &pe):
		// keep the last good list (or stay refused if there never was one); say so once per change
		u.mtime = st.ModTime()
		if u.loaded {
			u.setBroken(nil)
		}
		if u.OnChange != nil {
			u.OnChange(err, u.broken != nil)
		}
	case err != nil:
		u.setBroken(fmt.Errorf("%s: %w", u.revokedPath, err))
	default:
		u.revoked, u.mtime, u.loaded = m, st.ModTime(), true
		u.setBroken(nil)
	}
	return nil
}

type parseError struct{ error }

func readRevoked(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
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
			return nil, parseError{fmt.Errorf("%s: %q is not a 12-character user id", path, line)}
		}
		m[strings.ToLower(line)] = true
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return m, nil
}

// Allowed reports whether a user may (still) connect. A list that does not
// parse keeps the last good one; a missing or unreadable list refuses everyone
// (ErrRevocationUnavailable) until it is back.
func (u *Users) Allowed(t UserToken) error {
	exp := int64(t.Expires)
	if u.Expiry != nil {
		if v, ok := u.Expiry(t.IDHex()); ok {
			exp = v
		}
	}
	if exp != 0 && u.now().Unix() >= exp {
		return ErrUserExpired
	}
	u.mu.Lock()
	_ = u.reload(false)
	rev, broken := u.revoked[t.IDHex()], u.broken
	u.mu.Unlock()
	if rev {
		return ErrUserRevoked
	}
	if broken != nil {
		return ErrRevocationUnavailable
	}
	if u.Check != nil {
		return u.Check(t.IDHex())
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

// NumMasters is the number of master keys (two during a rotation).
func (u *Users) NumMasters() int { return len(u.masters) }

// HelloKeyOf is the hello key (UserHelloKey) of master i.
func (u *Users) HelloKeyOf(i int) []byte { return UserHelloKey(u.masters[i]) }

// KeyFor derives the user key of a token from master i without any policy check; the
// caller checks Allowed once the handshake proved the client holds the key.
func (u *Users) KeyFor(i int, tokenBytes []byte) ([]byte, UserToken, error) {
	t, err := ParseUserToken(tokenBytes)
	if err != nil {
		return nil, t, err
	}
	return UserKey(u.masters[i], t), t, nil
}
