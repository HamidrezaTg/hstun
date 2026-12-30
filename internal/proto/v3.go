package proto

// Handshake v3: an authenticated hello and a forward-secret session key. The exact message
// formats, labels and KDF inputs are in docs/protocol-v3.md; keep the two in step.
//
//	C -> S Hello     = header | name block | HMAC(psk, hello fields)
//	S -> C Challenge = nonce_s | epk_s | HMAC(psk, hello hash | nonce_s | epk_s)     (only for a hello that verified)
//	C -> S Proof     = HMAC(kc_c, transcript hash)
//	S -> C Accept    = HMAC(kc_s, transcript hash | proof)
//
// The session key is HKDF over the PSK and the X25519 shared secret of two ephemeral keys,
// salted with the transcript hash, so a PSK that leaks later does not open recorded sessions.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"hstun/internal/auth"
)

const (
	// HelloV2 and HelloV3 are the hello versions (the byte after the magic).
	HelloV2 = 2
	HelloV3 = 3

	// Name block kinds (the hello's flags byte).
	nameStatic     = 0 // sealed under the static key's hello key (the name is the client's name)
	nameTokenClear = 1 // a per-user token in clear (a user key without a hello key)
	nameTokenSeal  = 2 // a per-user token sealed under the master's hello key

	helloHeaderV3 = 4 + 1 + 1 + 1 + 1 + 8 + NonceLen + 32 // magic ver carrier keyid flags time nonce_c epk_c
	macLen        = 32
	gcmTag        = 16
	epkLen        = 32
	chalLenV3     = NonceLen + epkLen + macLen

	// DefaultWindow is the accepted difference between a hello's timestamp and the exit's clock.
	DefaultWindow = 120 * time.Second
	// maxReplay caps the hello nonces remembered (they are only added for hellos that verified).
	maxReplay = 1 << 18
	// maxReplayPerKey caps the nonces one key may hold at a time (about 34 hellos a second over the 240 s a nonce is
	// remembered): a valid key holder that floods hellos is refused alone, and the cache stays free for everyone else.
	maxReplayPerKey = 8192
)

// v3 labels. Every MAC and every KDF use has its own; Mac3 length-prefixes them.
const (
	lblHelloMac  = "hstun3 hello mac"
	lblHelloName = "hstun3 hello name"
	lblChallenge = "hstun3 challenge"
	lblProof     = "hstun3 proof"
	lblAccept    = "hstun3 accept"
	lblConfirmC  = "hstun3 confirm client"
	lblConfirmS  = "hstun3 confirm server"
	lblSession   = "hstun3 session"
)

var (
	// ErrProtocolTooOld is a v2 hello to an exit with min_protocol = 3.
	ErrProtocolTooOld = errors.New("protocol_too_old")
	// ErrReplay is a hello whose nonce was already seen inside the window.
	ErrReplay = errors.New("replayed_hello")
	// ErrKeyBusy is a verified hello from a key that already holds its share of the replay cache.
	ErrKeyBusy = errors.New("too_many_hellos_for_key")
)

// SkewError is a hello that verified (the client holds the key) but whose timestamp is
// outside the window: the client's clock, or the exit's, is wrong.
type SkewError struct {
	Skew   time.Duration // client minus exit: positive when the client's clock is ahead
	Window time.Duration
	Name   string
}

func (e *SkewError) Error() string {
	dir := "ahead of"
	d := e.Skew
	if d < 0 {
		dir, d = "behind", -d
	}
	return fmt.Sprintf("clock_skew: the client's clock (%s) is %s %s this exit's, more than the accepted %s; set the device clock", e.Name, d.Round(time.Second), dir, e.Window)
}

// NoAnswerError is what a client sees when the exit closes the connection or answers the
// hello with something that is not a challenge. A 0.9.x exit answers a v3 hello that way
// (it does not know the version), and so does any exit for a hello it will not answer.
type NoAnswerError struct{ Err error }

func (e *NoAnswerError) Error() string { return "no answer to the hello: " + e.Err.Error() }
func (e *NoAnswerError) Unwrap() error { return e.Err }

// Clean reports that the peer answered or closed (a 404, an end of stream) rather than
// that nothing came before a deadline: only a clean refusal says "this exit does not do v3".
func (e *NoAnswerError) Clean() bool {
	var ne net.Error
	if errors.As(e.Err, &ne) && ne.Timeout() {
		return false
	}
	return !errors.Is(e.Err, context.DeadlineExceeded) && !errors.Is(e.Err, context.Canceled)
}

type helloV3 struct {
	Carrier, KeyID, Flags byte
	Time                  uint64
	NonceC                [NonceLen]byte
	EpkC                  [epkLen]byte
	Name                  []byte // the name block as sent
	Mac                   []byte
	raw                   []byte
}

func (h *helloV3) header() []byte { return h.raw[:helloHeaderV3] }

func nameBlockLen(flags byte) (int, bool) {
	switch flags {
	case nameStatic, nameTokenSeal:
		return NameLen + gcmTag, true
	case nameTokenClear:
		return auth.TokenLen, true
	}
	return 0, false
}

func parseHelloV3(b []byte) (*helloV3, error) {
	if len(b) < helloHeaderV3+auth.TokenLen+macLen {
		return nil, ErrTooLong
	}
	if string(b[:4]) != Magic {
		return nil, ErrBadMagic
	}
	if b[4] != HelloV3 {
		return nil, ErrBadVersion
	}
	h := &helloV3{Carrier: b[5], KeyID: b[6], Flags: b[7], Time: binary.BigEndian.Uint64(b[8:16]), raw: b}
	nl, ok := nameBlockLen(h.Flags)
	if !ok || len(b) != helloHeaderV3+nl+macLen {
		return nil, errors.New("bad hello shape")
	}
	copy(h.NonceC[:], b[16:16+NonceLen])
	copy(h.EpkC[:], b[16+NonceLen:helloHeaderV3])
	h.Name = b[helloHeaderV3 : helloHeaderV3+nl]
	h.Mac = b[helloHeaderV3+nl:]
	return h, nil
}

// nameAEAD is the AES-256-GCM that seals one hello's name block: a key unique to the hello
// (HKDF of the hello key salted with nonce_c), so the fixed zero nonce is never reused.
func nameAEAD(helloKey []byte, nonceC []byte) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, helloKey, nonceC, lblHelloName, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

var zeroNonce [12]byte

// dummyKey stands in for a key id the exit does not know (see verifyHello).
var dummyKey [32]byte

// randomBytes and newShare are the sources of the handshake's randomness; tests replace
// them to produce the golden vectors.
var (
	randomBytes = func(b []byte) error { _, err := rand.Read(b); return err }
	newShare    = func() (*ecdh.PrivateKey, error) { return ecdh.X25519().GenerateKey(rand.Reader) }
)

// ClientConfig selects what the client's hello says.
type ClientConfig struct {
	Carrier byte
	// Name is the client name, or (a per-user key) the 16 token bytes as a string.
	Name string
	// Version is HelloV3 (the default, also for 0) or HelloV2 (a legacy hello, for an exit
	// that does not know v3).
	Version int
	// HelloKey is the per-master hello key of a per-user client (auth.UserHelloKey); with
	// it the token travels sealed, without it in clear inside the authenticated hello.
	HelloKey []byte
	// Now is the clock the hello's timestamp comes from (default time.Now); the client
	// shifts it by the skew it measured against the exit's Date header.
	Now func() time.Time
}

// NewClientState starts a handshake of the configured version and returns the hello body.
func NewClientState(key []byte, cfg ClientConfig) (*ClientState, []byte, error) {
	if cfg.Version == HelloV2 {
		return ClientBegin(key, cfg.Carrier, cfg.Name)
	}
	if cfg.Version != 0 && cfg.Version != HelloV3 {
		return nil, nil, fmt.Errorf("proto: unknown version %d", cfg.Version)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	h := &helloV3{Carrier: cfg.Carrier, KeyID: auth.KeyID(key), Time: uint64(now().Unix())}
	if err := randomBytes(h.NonceC[:]); err != nil {
		return nil, nil, err
	}
	esk, err := newShare()
	if err != nil {
		return nil, nil, err
	}
	copy(h.EpkC[:], esk.PublicKey().Bytes())
	name := PackName(cfg.Name)
	var block []byte
	switch {
	case auth.IsUserToken(name[:]) && len(cfg.HelloKey) == 0:
		h.Flags, block = nameTokenClear, name[:]
	default:
		hk := cfg.HelloKey
		h.Flags = nameTokenSeal
		if !auth.IsUserToken(name[:]) {
			hk, h.Flags = auth.HelloKey(key), nameStatic
		}
		bl, _ := nameBlockLen(h.Flags)
		head := make([]byte, 0, helloHeaderV3+bl+macLen)
		head = appendHeaderV3(head, h)
		aead, err := nameAEAD(hk, h.NonceC[:])
		if err != nil {
			return nil, nil, err
		}
		block = aead.Seal(nil, zeroNonce[:], name[:], head)
	}
	hello := appendHeaderV3(make([]byte, 0, helloHeaderV3+len(block)+macLen), h)
	hello = append(hello, block...)
	hello = append(hello, auth.Mac3(key, lblHelloMac, hello)...)
	st := &ClientState{key: key, hb: hello, v3: &clientV3{esk: esk, hello: hello}}
	return st, hello, nil
}

func appendHeaderV3(b []byte, h *helloV3) []byte {
	b = append(b, Magic...)
	b = append(b, HelloV3, h.Carrier, h.KeyID, h.Flags)
	b = binary.BigEndian.AppendUint64(b, h.Time)
	b = append(b, h.NonceC[:]...)
	return append(b, h.EpkC[:]...)
}

type clientV3 struct {
	esk   *ecdh.PrivateKey // dropped (nil) as soon as the shared secret is computed
	hello []byte
	th    []byte
	proof []byte
	kcS   []byte
	sk    []byte
}

// challenge verifies the server's challenge, runs the DH and derives the keys.
func (s *ClientState) challengeV3(chal []byte) ([]byte, error) {
	c := s.v3
	if len(chal) != chalLenV3 {
		return nil, errors.New("bad challenge length")
	}
	hh := sha256.Sum256(c.hello)
	if !auth.Equal(chal[NonceLen+epkLen:], auth.Mac3(s.key, lblChallenge, hh[:], chal[:NonceLen+epkLen])) {
		return nil, errors.New("server failed to prove it knows the key")
	}
	if c.esk == nil {
		return nil, errors.New("challenge already consumed")
	}
	epks, err := ecdh.X25519().NewPublicKey(chal[NonceLen : NonceLen+epkLen])
	if err != nil {
		return nil, fmt.Errorf("bad server share: %w", err)
	}
	dh, err := c.esk.ECDH(epks)
	c.esk = nil // the ephemeral private key is not kept past the handshake
	if err != nil {
		return nil, fmt.Errorf("bad server share: %w", err)
	}
	th := transcript(c.hello, chal)
	kcC, kcS, sk, err := deriveV3(s.key, dh, th)
	clear(dh)
	if err != nil {
		return nil, err
	}
	c.th, c.kcS, c.sk = th, kcS, sk
	c.proof = auth.Mac3(kcC, lblProof, th)
	return c.proof, nil
}

func (s *ClientState) acceptV3(acc []byte) (*ClientResult, error) {
	c := s.v3
	if c.sk == nil || !auth.Equal(acc, auth.Mac3(c.kcS, lblAccept, c.th, c.proof)) {
		return nil, errors.New("server failed to prove it knows the key")
	}
	return &ClientResult{SessionKey: c.sk, Version: HelloV3}, nil
}

func transcript(hello, chal []byte) []byte {
	h := sha256.New()
	h.Write([]byte(lblSession))
	h.Write(hello)
	h.Write(chal)
	return h.Sum(nil)
}

// deriveV3 is the key schedule: prk = HKDF-Extract(salt = transcript hash, ikm = dh | psk);
// the confirmation keys and the session key are separate Expand outputs.
func deriveV3(psk, dh, th []byte) (kcC, kcS, sk []byte, err error) {
	ikm := make([]byte, 0, len(dh)+len(psk))
	ikm = append(append(ikm, dh...), psk...)
	prk, err := hkdf.Extract(sha256.New, ikm, th)
	clear(ikm)
	if err != nil {
		return nil, nil, nil, err
	}
	if kcC, err = hkdf.Expand(sha256.New, prk, lblConfirmC, 32); err != nil {
		return
	}
	if kcS, err = hkdf.Expand(sha256.New, prk, lblConfirmS, 32); err != nil {
		return
	}
	sk, err = hkdf.Expand(sha256.New, prk, lblSession, 32)
	return
}

type serverV3 struct {
	used  bool // the proof was checked once (a second Finish is refused)
	hello []byte
	chal  []byte
	th    []byte
	kcC   []byte
	kcS   []byte
	sk    []byte
}

// replayCache remembers hello nonces for twice the window (a hello is accepted up to a
// window before and after its timestamp, so a copy can arrive up to two windows after the
// first). Nonces are added only for hellos that verified, so a prober cannot fill it.
type replayCache struct {
	m     map[[NonceLen]byte]time.Time
	q     []replayEntry  // oldest first; expiry is monotone because ttl is constant
	owned map[string]int // nonces held per owner (the key that sent the hello)
}

type replayEntry struct {
	n     [NonceLen]byte
	exp   time.Time
	owner string
}

// replayVerdict is the answer of replayCache.addFor.
type replayVerdict int

const (
	replayFresh replayVerdict = iota
	replayDup                 // the nonce was seen before
	replayBusy                // the owner holds its share, or the whole cache is full
)

// add reports false when n is already remembered or the cache is full (no owner).
func (c *replayCache) add(n [NonceLen]byte, now time.Time, ttl time.Duration) bool {
	return c.addFor("", n, now, ttl) == replayFresh
}

// addFor remembers n for owner. An owner may hold maxReplayPerKey nonces; beyond that only that owner is refused.
func (c *replayCache) addFor(owner string, n [NonceLen]byte, now time.Time, ttl time.Duration) replayVerdict {
	for len(c.q) > 0 && !now.Before(c.q[0].exp) {
		e := c.q[0]
		delete(c.m, e.n)
		if e.owner != "" {
			if c.owned[e.owner]--; c.owned[e.owner] <= 0 {
				delete(c.owned, e.owner)
			}
		}
		c.q = c.q[1:]
	}
	if _, dup := c.m[n]; dup {
		return replayDup
	}
	if len(c.m) >= maxReplay || (owner != "" && c.owned[owner] >= maxReplayPerKey) {
		return replayBusy
	}
	exp := now.Add(ttl)
	c.m[n] = exp
	c.q = append(c.q, replayEntry{n, exp, owner})
	if owner != "" {
		if c.owned == nil {
			c.owned = map[string]int{}
		}
		c.owned[owner]++
	}
	return replayFresh
}

type v3Candidate struct {
	key  []byte
	user *auth.UserToken
	name []byte
}

// beginV3 verifies a v3 hello and, only if it verifies, answers with a challenge. Every
// failure is an error the carrier turns into the same answer as a missing path.
func (a *Acceptor) beginV3(hb []byte) (*ServerState, []byte, error) {
	h, err := parseHelloV3(hb)
	if err != nil {
		return nil, nil, fmt.Errorf("bad_hello: %w", err)
	}
	cand, err := a.verifyHello(h)
	if err != nil {
		return nil, nil, err
	}
	now := a.now()
	name := string(cand.name)
	if cand.user != nil {
		name = "user-" + cand.user.IDHex()
	}
	// From here on the client holds the key, so the reasons may be specific (they go to the log only).
	if skew := time.Unix(int64(h.Time), 0).Sub(now); skew > a.window || skew < -a.window {
		return nil, nil, &SkewError{Skew: skew, Window: a.window, Name: name}
	}
	if cand.user != nil && a.kr.Users != nil {
		if err := a.kr.Users.Allowed(*cand.user); err != nil {
			return nil, nil, fmt.Errorf("user_key: %v: %w", err, ErrUnknownKey)
		}
	}
	a.mu.Lock()
	verdict := a.replay.addFor(name, h.NonceC, now, 2*a.window)
	a.mu.Unlock()
	switch verdict {
	case replayDup:
		return nil, nil, fmt.Errorf("%w (%s)", ErrReplay, name)
	case replayBusy:
		return nil, nil, fmt.Errorf("%w (%s)", ErrKeyBusy, name)
	}
	esk, err := newShare()
	if err != nil {
		return nil, nil, err
	}
	chal := make([]byte, 0, chalLenV3)
	chal = chal[:NonceLen]
	if err := randomBytes(chal); err != nil {
		return nil, nil, err
	}
	chal = append(chal, esk.PublicKey().Bytes()...)
	hh := sha256.Sum256(hb)
	chal = append(chal, auth.Mac3(cand.key, lblChallenge, hh[:], chal)...)
	epkc, err := ecdh.X25519().NewPublicKey(h.EpkC[:])
	if err != nil {
		return nil, nil, fmt.Errorf("bad_hello: %w", err)
	}
	dh, err := esk.ECDH(epkc)
	esk = nil // the ephemeral private key is not kept past the DH
	if err != nil {
		return nil, nil, fmt.Errorf("bad_hello: %w", err)
	}
	th := transcript(hb, chal)
	kcC, kcS, sk, err := deriveV3(cand.key, dh, th)
	clear(dh)
	if err != nil {
		return nil, nil, err
	}
	s := &ServerState{h: &Hello{Version: HelloV3, Carrier: h.Carrier, KeyID: h.KeyID}, user: cand.user, name: name,
		v3: &serverV3{hello: append([]byte(nil), hb...), chal: chal, th: th, kcC: kcC, kcS: kcS, sk: sk}}
	return s, chal, nil
}

// verifyHello finds the key the hello's MAC verifies under (and opens the name block). It
// tries every candidate before it answers so the time does not say which one matched.
func (a *Acceptor) verifyHello(h *helloV3) (*v3Candidate, error) {
	var found *v3Candidate
	check := func(c v3Candidate) {
		want := auth.Mac3(c.key, lblHelloMac, h.raw[:len(h.raw)-macLen])
		if auth.Equal(h.Mac, want) && found == nil {
			cc := c
			found = &cc
		}
	}
	users := a.kr.Users
	switch h.Flags {
	case nameStatic:
		k, ok := a.kr.Get(h.KeyID)
		if !ok {
			// The same work as for a known id (a MAC and a failed open), so the time does not say
			// which key ids exist.
			check(v3Candidate{key: dummyKey[:]})
			_, _ = openName(auth.HelloKey(dummyKey[:]), h)
			return nil, fmt.Errorf("unknown_key_id %02x: %w", h.KeyID, ErrUnknownKey)
		}
		check(v3Candidate{key: k})
		// Open the name block whether or not the MAC matched, so a hello under a known id
		// with a wrong MAC costs what one under an unknown id costs (probe timing parity).
		name, nerr := openName(auth.HelloKey(k), h)
		if found != nil {
			if nerr == nil {
				found.name = bytesTrim(name)
			} else {
				found = nil
			}
		}
	case nameTokenClear, nameTokenSeal:
		if users == nil {
			return nil, fmt.Errorf("user_key: user keys are not enabled on this exit: %w", ErrUnknownKey)
		}
		for i := 0; i < users.NumMasters(); i++ {
			tok := h.Name
			if h.Flags == nameTokenSeal {
				t, err := openName(users.HelloKeyOf(i), h)
				if err != nil {
					continue
				}
				tok = t
			}
			k, t, err := users.KeyFor(i, tok)
			if err != nil || auth.KeyID(k) != h.KeyID {
				continue
			}
			check(v3Candidate{key: k, user: &t, name: tok})
		}
	}
	if found == nil {
		return nil, fmt.Errorf("bad_hello_mac (key id %02x): %w", h.KeyID, ErrBadProof)
	}
	return found, nil
}

func bytesTrim(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

func openName(helloKey []byte, h *helloV3) ([]byte, error) {
	aead, err := nameAEAD(helloKey, h.NonceC[:])
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, zeroNonce[:], h.Name, h.header())
}

func (s *ServerState) finishV3(proof []byte) (*ServerResult, []byte, error) {
	c := s.v3
	if c.used {
		return nil, nil, fmt.Errorf("bad_proof: %w", ErrBadProof)
	}
	c.used = true
	if !auth.Equal(proof, auth.Mac3(c.kcC, lblProof, c.th)) {
		return nil, nil, fmt.Errorf("bad_proof: %w", ErrBadProof)
	}
	acc := auth.Mac3(c.kcS, lblAccept, c.th, proof)
	return &ServerResult{KeyID: s.h.KeyID, Name: s.name, Carrier: s.h.Carrier, SessionKey: c.sk, User: s.user, Version: HelloV3}, acc, nil
}
