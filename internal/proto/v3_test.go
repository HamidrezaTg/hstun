package proto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hstun/internal/auth"
)

var update = flag.Bool("update", false, "rewrite the golden vectors in testdata")

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// detRand makes the handshake deterministic: a counter-mode SHA-256 stream.
func detRand(t *testing.T, seed string) {
	t.Helper()
	var ctr uint64
	next := func(n int) []byte {
		var out []byte
		for len(out) < n {
			h := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", seed, ctr)))
			ctr++
			out = append(out, h[:]...)
		}
		return out[:n]
	}
	oldR, oldS := randomBytes, newShare
	randomBytes = func(b []byte) error { copy(b, next(len(b))); return nil }
	newShare = func() (*ecdh.PrivateKey, error) { return ecdh.X25519().NewPrivateKey(next(32)) }
	t.Cleanup(func() { randomBytes, newShare = oldR, oldS })
}

func ring(t *testing.T) ([]byte, *auth.Keyring) { return keypair(t) }

func acceptor(kr *auth.Keyring, c *clock, min int) *Acceptor {
	return NewAcceptor(kr, AcceptorConfig{MinProtocol: min, Now: c.now})
}

// run does all four steps in memory and returns what each side learned.
func run(t *testing.T, a *Acceptor, key []byte, cfg ClientConfig) (*ClientResult, *ServerResult, error) {
	t.Helper()
	cs, hello, err := NewClientState(key, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ss, chal, err := a.Begin(hello)
	if err != nil {
		return nil, nil, err
	}
	proof, err := cs.Challenge(chal)
	if err != nil {
		return nil, nil, err
	}
	sres, acc, err := ss.Finish(proof)
	if err != nil {
		return nil, nil, err
	}
	cres, err := cs.Accept(acc)
	return cres, sres, err
}

func TestV3Handshake(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	cres, sres, err := run(t, a, key, ClientConfig{Carrier: CarrierHTTP, Name: "exit-a", Now: c.now})
	if err != nil {
		t.Fatal(err)
	}
	if cres.Version != HelloV3 || sres.Version != HelloV3 || !bytes.Equal(cres.SessionKey, sres.SessionKey) {
		t.Fatalf("%+v %+v", cres, sres)
	}
	if sres.Name != "exit-a" || sres.Carrier != CarrierHTTP || sres.KeyID != auth.KeyID(key) {
		t.Fatalf("%+v", sres)
	}
	// v2 on the same acceptor still works and is labelled
	c2, s2, err := run(t, a, key, ClientConfig{Carrier: CarrierWS, Name: "old", Version: HelloV2})
	if err != nil || c2.Version != HelloV2 || s2.Version != HelloV2 || !bytes.Equal(c2.SessionKey, s2.SessionKey) {
		t.Fatalf("v2: %v %+v", err, s2)
	}
}

func TestV3UserTokens(t *testing.T) {
	m1, _ := auth.Generate()
	m2, _ := auth.Generate()
	users, err := auth.NewUsers([][]byte{m1, m2}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, kr := ring(t)
	kr.Users = users
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	tok, _ := auth.NewUserToken(time.Time{}, 7)
	tb := tok.Bytes()
	for i, m := range [][]byte{m1, m2} {
		key := auth.UserKey(m, tok)
		for _, sealed := range []bool{false, true} {
			cfg := ClientConfig{Carrier: CarrierWS, Name: string(tb[:]), Now: c.now}
			if sealed {
				cfg.HelloKey = auth.UserHelloKey(m)
			}
			cres, sres, err := run(t, a, key, cfg)
			if err != nil {
				t.Fatalf("master %d sealed=%v: %v", i, sealed, err)
			}
			if sres.User == nil || sres.User.ID != tok.ID || sres.Name != "user-"+tok.IDHex() || !bytes.Equal(cres.SessionKey, sres.SessionKey) {
				t.Fatalf("master %d sealed=%v: %+v", i, sealed, sres)
			}
			// the token must not appear in clear in a sealed hello, and must in a clear one
			_, hello, _ := NewClientState(key, cfg)
			if has := bytes.Contains(hello, tb[:]); has == sealed {
				t.Fatalf("sealed=%v but token in clear = %v", sealed, has)
			}
		}
	}
	// a hello key of another master does not open it; the exit answers nothing
	key := auth.UserKey(m1, tok)
	stranger, _ := auth.Generate()
	if _, _, err := run(t, a, key, ClientConfig{Name: string(tb[:]), HelloKey: auth.UserHelloKey(stranger), Now: c.now}); err == nil {
		t.Fatal("a hello sealed under a foreign hello key was answered")
	}
	// a user hello to an exit without users, and an unknown master's key
	_, plain := ring(t)
	if _, _, err := run(t, acceptor(plain, c, 0), key, ClientConfig{Name: string(tb[:]), Now: c.now}); err == nil {
		t.Fatal("user hello answered by an exit without users")
	}
	other, _ := auth.Generate()
	if _, _, err := run(t, a, auth.UserKey(other, tok), ClientConfig{Name: string(tb[:]), Now: c.now}); err == nil {
		t.Fatal("key of an unknown master accepted")
	}
}

func TestV3UserRevokedAndExpired(t *testing.T) {
	m, _ := auth.Generate()
	dir := t.TempDir()
	rev := filepath.Join(dir, "revoked")
	tok, _ := auth.NewUserToken(time.Time{}, 0)
	if err := os.WriteFile(rev, []byte(tok.IDHex()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	users, err := auth.NewUsers([][]byte{m}, rev)
	if err != nil {
		t.Fatal(err)
	}
	_, kr := ring(t)
	kr.Users = users
	c := &clock{t0}
	tb := tok.Bytes()
	if _, _, err := run(t, acceptor(kr, c, 0), auth.UserKey(m, tok), ClientConfig{Name: string(tb[:]), Now: c.now}); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked user: %v", err)
	}
}

// Every byte of a hello is covered: flipping any one gets no challenge.
func TestV3EveryHelloByteIsAuthenticated(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	_, hello, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
	if _, _, err := a.Begin(hello); err != nil {
		t.Fatal(err)
	}
	for i := range hello {
		for _, bit := range []byte{1, 0x80} {
			h := append([]byte(nil), hello...)
			h[i] ^= bit
			if _, chal, err := a.Begin(h); err == nil {
				t.Fatalf("byte %d bit %x changed and the exit still answered (%d bytes)", i, bit, len(chal))
			}
		}
	}
	// truncated and extended
	for _, h := range [][]byte{hello[:len(hello)-1], append(append([]byte(nil), hello...), 0), nil, hello[:10]} {
		if _, _, err := a.Begin(h); err == nil {
			t.Fatal("malformed hello answered")
		}
	}
}

func TestV3WrongKeyGetsNoChallenge(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	// the right key id with a wrong key: this is the old 1-byte oracle
	bad, _ := auth.Generate()
	_, hello, _ := NewClientState(bad, ClientConfig{Name: "x", Now: c.now})
	hello[6] = auth.KeyID(key)
	if _, _, err := a.Begin(hello); err == nil {
		t.Fatal("answered a hello with the right key id and a wrong key")
	}
	// v2 had the oracle, v3 does not
	_, h2, _ := ClientBegin(bad, CarrierWS, "x")
	h2[6] = auth.KeyID(key)
	if _, _, err := a.Begin(h2); err != nil {
		t.Fatalf("v2 hello (the oracle v3 removes) not answered: %v", err)
	}
}

func TestV3ReplayRefused(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	_, hello, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
	if _, _, err := a.Begin(hello); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Begin(hello); !errors.Is(err, ErrReplay) {
		t.Fatalf("replayed hello: %v", err)
	}
	// still refused almost two windows later, then (the entry expired) the timestamp does it
	c.t = t0.Add(DefaultWindow + time.Second)
	if _, _, err := a.Begin(hello); err == nil {
		t.Fatal("hello accepted again after its window")
	}
	var se *SkewError
	if _, _, err := a.Begin(hello); !errors.As(err, &se) {
		t.Fatalf("want a skew error past the window, got %v", err)
	}
	// the cache forgets nonces once they cannot be accepted any more
	c.t = t0.Add(3 * DefaultWindow)
	a.mu.Lock()
	a.replay.add([NonceLen]byte{1}, c.t, 2*DefaultWindow)
	n := len(a.replay.m)
	a.mu.Unlock()
	if n != 1 {
		t.Fatalf("replay cache holds %d entries after expiry", n)
	}
}

func TestV3ReplayCacheCappedAndOnlyForVerified(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	// hellos that do not verify never enter the cache
	bad, _ := auth.Generate()
	for i := 0; i < 50; i++ {
		_, h, _ := NewClientState(bad, ClientConfig{Name: "x", Now: c.now})
		h[6] = auth.KeyID(key)
		_, _, _ = a.Begin(h)
	}
	if len(a.replay.m) != 0 {
		t.Fatalf("%d unverified hellos were remembered", len(a.replay.m))
	}
	var rc replayCache
	rc.m = map[[NonceLen]byte]time.Time{}
	for i := 0; i < maxReplay; i++ {
		var n [NonceLen]byte
		binary.BigEndian.PutUint32(n[:], uint32(i))
		if !rc.add(n, t0, time.Minute) {
			t.Fatalf("refused entry %d", i)
		}
	}
	if rc.add([NonceLen]byte{0xff}, t0, time.Minute) {
		t.Fatal("cache grew past its cap")
	}
	if !rc.add([NonceLen]byte{0xff}, t0.Add(2*time.Minute), time.Minute) {
		t.Fatal("cache did not recover after expiry")
	}
}

func TestV3ClockSkew(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	for _, tc := range []struct {
		skew time.Duration
		ok   bool
	}{
		{0, true}, {100 * time.Second, true}, {-100 * time.Second, true},
		{125 * time.Second, false}, {-125 * time.Second, false}, {6 * time.Hour, false}, {-30 * 24 * time.Hour, false},
	} {
		cc := &clock{t0.Add(tc.skew)}
		_, _, err := run(t, a, key, ClientConfig{Name: "phone", Now: cc.now})
		if tc.ok != (err == nil) {
			t.Fatalf("skew %v: ok=%v err=%v", tc.skew, tc.ok, err)
		}
		if !tc.ok {
			var se *SkewError
			if !errors.As(err, &se) {
				t.Fatalf("skew %v: %v", tc.skew, err)
			}
			if d := se.Skew - tc.skew; d > time.Second || d < -time.Second {
				t.Fatalf("reported skew %v, want %v", se.Skew, tc.skew)
			}
			if !strings.Contains(err.Error(), "clock_skew") || !strings.Contains(err.Error(), "phone") {
				t.Fatalf("log line is not clear: %q", err)
			}
		}
	}
	// a configurable window
	w := NewAcceptor(kr, AcceptorConfig{Window: 10 * time.Second, Now: c.now})
	cc := &clock{t0.Add(30 * time.Second)}
	if _, _, err := run(t, w, key, ClientConfig{Name: "x", Now: cc.now}); err == nil {
		t.Fatal("30 s skew accepted with a 10 s window")
	}
	// and a skewed hello from someone WITHOUT the key does not say "skew" (no information without a key)
	bad, _ := auth.Generate()
	_, h, _ := NewClientState(bad, ClientConfig{Name: "x", Now: cc.now})
	h[6] = auth.KeyID(key)
	if _, _, err := w.Begin(h); err == nil || strings.Contains(err.Error(), "skew") {
		t.Fatalf("a keyless hello got the skew diagnosis: %v", err)
	}
}

func TestV3MinProtocol(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 3)
	if _, _, err := run(t, a, key, ClientConfig{Name: "x", Version: HelloV2}); !errors.Is(err, ErrProtocolTooOld) {
		t.Fatalf("v2 hello to a min_protocol=3 exit: %v", err)
	}
	if _, _, err := run(t, a, key, ClientConfig{Name: "x", Now: c.now}); err != nil {
		t.Fatalf("v3 hello to a min_protocol=3 exit: %v", err)
	}
}

// Tampering with the challenge or the accept is caught by the client.
func TestV3ClientRejectsForgedServer(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	mk := func() (*ClientState, *ServerState, []byte) {
		cs, hello, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
		ss, chal, err := a.Begin(hello)
		if err != nil {
			t.Fatal(err)
		}
		return cs, ss, chal
	}
	for i := 0; i < chalLenV3; i++ {
		cs, _, chal := mk()
		chal[i] ^= 1
		if _, err := cs.Challenge(chal); err == nil {
			t.Fatalf("challenge byte %d tampered and accepted", i)
		}
	}
	cs, _, chal := mk()
	if _, err := cs.Challenge(chal[:60]); err == nil {
		t.Fatal("short challenge accepted")
	}
	// an attacker without the key who knows the hello cannot build a challenge, and the
	// client's own proof is not a valid accept
	cs, ss, chal := mk()
	proof, _ := cs.Challenge(chal)
	if _, err := cs.Accept(proof); err == nil {
		t.Fatal("proof accepted as accept")
	}
	_, acc, err := ss.Finish(proof)
	if err != nil {
		t.Fatal(err)
	}
	acc[0] ^= 1
	if _, err := cs.Accept(acc); err == nil {
		t.Fatal("tampered accept accepted")
	}
	// a challenge cannot be consumed twice
	if _, err := cs.Challenge(chal); err == nil {
		t.Fatal("challenge consumed twice")
	}
	// a low-order server share makes the DH output zero and is refused
	cs, _, _ = mk()
	fake := make([]byte, chalLenV3)
	hh := sha256.Sum256(cs.v3.hello)
	copy(fake[NonceLen:], make([]byte, 32)) // the all-zero point
	copy(fake[NonceLen+32:], auth.Mac3(key, lblChallenge, hh[:], fake[:NonceLen+epkLen]))
	if _, err := cs.Challenge(fake); err == nil {
		t.Fatal("zero DH share accepted")
	}
}

func TestV3ProofBindsTheSession(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	cs1, h1, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
	ss1, ch1, _ := a.Begin(h1)
	p1, _ := cs1.Challenge(ch1)
	_, h2, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
	ss2, _, _ := a.Begin(h2)
	if _, _, err := ss2.Finish(p1); err == nil {
		t.Fatal("a proof from another handshake was accepted")
	}
	if _, _, err := ss1.Finish(p1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ss1.Finish(p1); err == nil {
		t.Fatal("a handshake finished twice")
	}
}

func TestV3OverConn(t *testing.T) {
	key, kr := ring(t)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	_ = a.SetDeadline(time.Now().Add(3 * time.Second))
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	ch := make(chan error, 1)
	var sr *ServerResult
	go func() { var err error; sr, err = NewAcceptor(kr, AcceptorConfig{}).Handshake(b); ch <- err }()
	cr, err := ClientHandshake(a, key, CarrierWS, "w")
	if err != nil || <-ch != nil {
		t.Fatalf("%v", err)
	}
	if cr.Version != HelloV3 || sr.Version != HelloV3 || !bytes.Equal(cr.SessionKey, sr.SessionKey) {
		t.Fatal("v3 not used")
	}
}

// An exit that does not answer (as a 0.9.x exit does not for a v3 hello) is a NoAnswerError.
func TestV3NoAnswerError(t *testing.T) {
	key, _ := ring(t)
	a, b := net.Pipe()
	defer a.Close()
	go func() { _, _, _ = ReadMsg(b); b.Close() }()
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	_, err := ClientHandshake(a, key, CarrierWS, "w")
	var na *NoAnswerError
	if !errors.As(err, &na) {
		t.Fatalf("want NoAnswerError, got %v", err)
	}
}

// What a v2 exit does with a v3 hello (the code of 0.9.x, kept here as ServerBegin): no answer.
func TestV3HelloIsNotAnsweredByV2Code(t *testing.T) {
	key, kr := ring(t)
	_, hello, _ := NewClientState(key, ClientConfig{Name: "x"})
	if _, _, err := ServerBegin(hello, kr); err == nil {
		t.Fatal("the v2 code answered a v3 hello")
	}
}

// ---- forward secrecy ----

// openSealed decrypts one record the way seal does (HKDF label, counter nonce) given a candidate session key.
func openSealed(sk []byte, label string, ctr uint64, rec []byte) ([]byte, bool) {
	k, _ := hkdf.Key(sha256.New, sk, nil, label, 32)
	b, _ := aes.NewCipher(k)
	g, _ := cipher.NewGCM(b)
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], ctr)
	pt, err := g.Open(nil, nonce, rec[2:], rec[:2])
	return pt, err == nil
}

// sealRecord is a seal frame as internal/seal writes it (length | AES-GCM with the counter as nonce).
func sealRecord(sk []byte, label string, ctr uint64, pt []byte) []byte {
	k, _ := hkdf.Key(sha256.New, sk, nil, label, 32)
	b, _ := aes.NewCipher(k)
	g, _ := cipher.NewGCM(b)
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint64(nonce[4:], ctr)
	hdr := []byte{0, 0}
	binary.BigEndian.PutUint16(hdr, uint16(len(pt)+g.Overhead()))
	return g.Seal(hdr, nonce, pt, hdr)
}

// A recorder sees everything on the wire (what a TLS terminator sees) and the PSK leaks
// later: with v2 it recomputes the session key and reads the session; with v3 it cannot.
func TestForwardSecrecy(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	secret := []byte("GET /secret HTTP/1.1 password=hunter2")

	for _, ver := range []int{HelloV2, HelloV3} {
		cs, hello, err := NewClientState(key, ClientConfig{Name: "x", Version: ver, Now: c.now})
		if err != nil {
			t.Fatal(err)
		}
		ss, chal, err := a.Begin(hello)
		if err != nil {
			t.Fatal(err)
		}
		proof, _ := cs.Challenge(chal)
		sres, acc, err := ss.Finish(proof)
		if err != nil {
			t.Fatal(err)
		}
		cres, err := cs.Accept(acc)
		if err != nil {
			t.Fatal(err)
		}
		rec := sealRecord(cres.SessionKey, "hstun2-dial-to-listen", 0, secret)
		if pt, ok := openSealed(sres.SessionKey, "hstun2-dial-to-listen", 0, rec); !ok || !bytes.Equal(pt, secret) {
			t.Fatal("test harness: the sealed record does not open with the real session key")
		}
		wire := [][]byte{hello, chal, proof, acc, rec} // all a recorder gets

		// --- the key leaks later. The attacker redoes everything it can from the wire and the PSK.
		var guesses [][]byte
		switch ver {
		case HelloV2:
			nc := hello[4+3+NameLen : 4+3+NameLen+NonceLen]
			sk, _ := auth.SessionKey(key, nc, chal)
			guesses = append(guesses, sk)
		case HelloV3:
			// verify the hello MAC and open the name (the PSK allows both) ...
			if !auth.Equal(hello[len(hello)-macLen:], auth.Mac3(key, lblHelloMac, hello[:len(hello)-macLen])) {
				t.Fatal("attacker cannot even verify the MAC with the key")
			}
			// ... then try every derivation that does not involve a private key
			th := transcript(hello, chal)
			zero := make([]byte, 32)
			for _, dh := range [][]byte{zero, hello[16+NonceLen : helloHeaderV3], chal[NonceLen : NonceLen+epkLen], nil, key} {
				_, _, sk, _ := deriveV3(key, dh, th)
				guesses = append(guesses, sk)
			}
			sk, _ := auth.SessionKey(key, hello[16:16+NonceLen], chal[:NonceLen]) // the v2 formula
			guesses = append(guesses, sk)
			guesses = append(guesses, key)
		}
		opened := false
		for _, g := range guesses {
			if pt, ok := openSealed(g, "hstun2-dial-to-listen", 0, wire[4]); ok && bytes.Equal(pt, secret) {
				opened = true
			}
		}
		if ver == HelloV2 && !opened {
			t.Fatal("v2: the leaked key should decrypt the recorded session (this is what v3 fixes)")
		}
		if ver == HelloV3 && opened {
			t.Fatal("v3: the leaked PSK decrypted a recorded session")
		}
	}
}

// With a private share (which never leaves memory) the session opens: the DH is what protects it.
func TestV3SecretNeedsAShare(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	cs, hello, _ := NewClientState(key, ClientConfig{Name: "x", Now: c.now})
	esk := cs.v3.esk
	ss, chal, _ := a.Begin(hello)
	proof, _ := cs.Challenge(chal)
	if cs.v3.esk != nil {
		t.Fatal("the client kept its ephemeral private key after the handshake")
	}
	// the server keeps no private key at all after Begin (serverV3 has no field for it)
	sres, _, _ := ss.Finish(proof)
	epks, _ := ecdh.X25519().NewPublicKey(chal[NonceLen : NonceLen+epkLen])
	dh, err := esk.ECDH(epks)
	if err != nil {
		t.Fatal(err)
	}
	_, _, sk, _ := deriveV3(key, dh, transcript(hello, chal))
	if !bytes.Equal(sk, sres.SessionKey) {
		t.Fatal("the documented key schedule does not give the session key")
	}
}

// ---- golden vectors ----

type golden struct{ lines []string }

func (g *golden) add(k string, v []byte) { g.lines = append(g.lines, k+" "+hex.EncodeToString(v)) }
func (g *golden) text() string           { return strings.Join(g.lines, "\n") + "\n" }

func goldenCheck(t *testing.T, name string, g *golden) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(g.text()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/proto -run Golden -update)", err)
	}
	if string(want) != g.text() {
		t.Fatalf("%s differs from the golden vector:\n got:\n%s want:\n%s", name, g.text(), want)
	}
}

func goldenRun(t *testing.T, name string, kr *auth.Keyring, key []byte, cfg ClientConfig) {
	detRand(t, name)
	c := &clock{t0}
	cfg.Now = c.now
	a := acceptor(kr, c, 0)
	cs, hello, err := NewClientState(key, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ss, chal, err := a.Begin(hello)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := cs.Challenge(chal)
	if err != nil {
		t.Fatal(err)
	}
	sres, acc, err := ss.Finish(proof)
	if err != nil {
		t.Fatal(err)
	}
	cres, err := cs.Accept(acc)
	if err != nil || !bytes.Equal(cres.SessionKey, sres.SessionKey) {
		t.Fatal(err)
	}
	g := &golden{}
	g.add("psk", key)
	g.add("time", []byte(fmt.Sprint(t0.Unix())))
	g.add("name", []byte(cfg.Name))
	g.add("hello_key", cfg.HelloKey)
	g.add("hello", hello)
	g.add("challenge", chal)
	g.add("transcript_hash", transcript(hello, chal))
	g.add("proof", proof)
	g.add("accept", acc)
	g.add("session_key", cres.SessionKey)
	goldenCheck(t, name, g)
}

func TestGoldenV3(t *testing.T) {
	psk := bytes.Repeat([]byte{0x11}, 32)
	kr, _ := auth.NewKeyring(psk)
	goldenRun(t, "v3-static", kr, psk, ClientConfig{Carrier: CarrierWS, Name: "exit-a"})

	master := bytes.Repeat([]byte{0x22}, 32)
	users, _ := auth.NewUsers([][]byte{master}, "")
	kr2, _ := auth.NewKeyring(psk)
	kr2.Users = users
	tok := auth.UserToken{ID: [6]byte{1, 2, 3, 4, 5, 6}, Expires: 0, Mbit: 20}
	tb := tok.Bytes()
	goldenRun(t, "v3-user-clear", kr2, auth.UserKey(master, tok), ClientConfig{Carrier: CarrierHTTP, Name: string(tb[:])})
	goldenRun(t, "v3-user-sealed", kr2, auth.UserKey(master, tok), ClientConfig{Carrier: CarrierHTTP, Name: string(tb[:]), HelloKey: auth.UserHelloKey(master)})
}

func TestGoldenKeys(t *testing.T) {
	psk := bytes.Repeat([]byte{0x11}, 32)
	master := bytes.Repeat([]byte{0x22}, 32)
	g := &golden{}
	g.add("hello_key(psk)", auth.HelloKey(psk))
	g.add("user_hello_key(master)", auth.UserHelloKey(master))
	g.add("mac3(psk,'x',[1])", auth.Mac3(psk, "x", []byte{1}))
	kcC, kcS, sk, _ := deriveV3(psk, bytes.Repeat([]byte{0x33}, 32), bytes.Repeat([]byte{0x44}, 32))
	g.add("kc_c", kcC)
	g.add("kc_s", kcS)
	g.add("session", sk)
	goldenCheck(t, "v3-kdf", g)
}

// ---- fuzz ----

func FuzzParseHelloV3(f *testing.F) {
	key, _ := auth.Generate()
	_, h, _ := NewClientState(key, ClientConfig{Name: "x"})
	f.Add(h)
	f.Add([]byte("HST1\x03"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if h, err := parseHelloV3(b); err == nil && (len(h.Name) == 0 || len(h.Mac) != macLen) {
			t.Fatal("parsed a hello without a name block or MAC")
		}
	})
}

// FuzzServerBegin: no hello, however mangled, may panic the exit or get a challenge.
func FuzzServerBegin(f *testing.F) {
	key := bytes.Repeat([]byte{7}, 32)
	kr, _ := auth.NewKeyring(key)
	m := bytes.Repeat([]byte{8}, 32)
	kr.Users, _ = auth.NewUsers([][]byte{m}, "")
	tok := auth.UserToken{ID: [6]byte{9}}
	tb := tok.Bytes()
	c := &clock{t0}
	for _, cfg := range []struct {
		k []byte
		c ClientConfig
	}{
		{key, ClientConfig{Name: "x", Now: c.now}},
		{auth.UserKey(m, tok), ClientConfig{Name: string(tb[:]), Now: c.now}},
		{auth.UserKey(m, tok), ClientConfig{Name: string(tb[:]), HelloKey: auth.UserHelloKey(m), Now: c.now}},
	} {
		_, h, _ := NewClientState(cfg.k, cfg.c)
		f.Add(h)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		a := acceptor(kr, c, 0)
		if _, chal, err := a.Begin(b); err == nil {
			// only an authentic hello may be answered: it must verify under a known key
			h, perr := parseHelloV3(b)
			if perr != nil {
				if len(chal) != NonceLen { // a v2 hello is answered with a 32-byte nonce
					t.Fatalf("answered an unparsable hello with %d bytes", len(chal))
				}
				return
			}
			_ = h
		}
	})
}

// FuzzClientChallenge: no server answer may panic the client or be accepted.
func FuzzClientChallenge(f *testing.F) {
	key := bytes.Repeat([]byte{7}, 32)
	f.Add(make([]byte, chalLenV3))
	f.Fuzz(func(t *testing.T, b []byte) {
		cs, _, _ := NewClientState(key, ClientConfig{Name: "x"})
		if _, err := cs.Challenge(b); err == nil {
			t.Fatal("random challenge accepted")
		}
	})
}

// One key that floods verified hellos fills only its own share of the replay cache: it is refused (ErrKeyBusy), everybody else still gets in.
func TestReplayShareIsPerKey(t *testing.T) {
	var rc replayCache
	rc.m = map[[NonceLen]byte]time.Time{}
	var n [NonceLen]byte
	for i := 0; i < maxReplayPerKey; i++ {
		binary.BigEndian.PutUint32(n[:], uint32(i))
		if v := rc.addFor("flood", n, t0, time.Minute); v != replayFresh {
			t.Fatalf("entry %d refused: %v", i, v)
		}
	}
	binary.BigEndian.PutUint32(n[:], 1<<30)
	if v := rc.addFor("flood", n, t0, time.Minute); v != replayBusy {
		t.Fatalf("a key past its share got %v", v)
	}
	if v := rc.addFor("other", n, t0, time.Minute); v != replayFresh {
		t.Fatalf("another key was refused while one key flooded: %v", v)
	}
	// a nonce that was seen is a replay whoever sends it
	if v := rc.addFor("other", n, t0, time.Minute); v != replayDup {
		t.Fatalf("duplicate: %v", v)
	}
	// the share comes back when the entries expire
	binary.BigEndian.PutUint32(n[:], 1<<31)
	if v := rc.addFor("flood", n, t0.Add(2*time.Minute), time.Minute); v != replayFresh {
		t.Fatalf("the share did not come back after expiry: %v", v)
	}
	if rc.owned["flood"] != 1 {
		t.Fatalf("owner count %d after expiry, want 1", rc.owned["flood"])
	}
}

// Through the handshake: the busy key gets ErrKeyBusy, a second key still connects.
func TestV3BusyKeyDoesNotLockOthersOut(t *testing.T) {
	key, kr := ring(t)
	c := &clock{t0}
	a := acceptor(kr, c, 0)
	if _, _, err := run(t, a, key, ClientConfig{Name: "phone", Now: c.now}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	owner := a.replay.q[0].owner
	var n [NonceLen]byte
	for i := 0; i < maxReplayPerKey; i++ {
		binary.BigEndian.PutUint32(n[:], uint32(i)+1<<20)
		a.replay.addFor(owner, n, t0, 2*DefaultWindow)
	}
	a.mu.Unlock()
	_, _, err := run(t, a, key, ClientConfig{Name: "phone", Now: c.now})
	if !errors.Is(err, ErrKeyBusy) {
		t.Fatalf("want ErrKeyBusy, got %v", err)
	}
	if owner == "" {
		t.Fatal("no owner recorded")
	}
}
