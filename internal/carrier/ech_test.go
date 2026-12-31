package carrier

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

// echKey makes one ECH key pair and its serialized ECHConfig (version 0xfe0d, HPKE
// X25519 / HKDF-SHA256 / AES-128-GCM) for the public name.
func echKey(t *testing.T, id uint8, public string) tls.EncryptedClientHelloKey {
	t.Helper()
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var c []byte
	c = append(c, id)
	c = binary.BigEndian.AppendUint16(c, 0x0020) // DHKEM(X25519)
	c = binary.BigEndian.AppendUint16(c, 32)
	c = append(c, priv.PublicKey().Bytes()...)
	c = binary.BigEndian.AppendUint16(c, 4) // one cipher suite
	c = binary.BigEndian.AppendUint16(c, 0x0001)
	c = binary.BigEndian.AppendUint16(c, 0x0001)
	c = append(c, 64) // maximum name length
	c = append(c, byte(len(public)))
	c = append(c, public...)
	c = binary.BigEndian.AppendUint16(c, 0) // no extensions
	var cfg []byte
	cfg = binary.BigEndian.AppendUint16(cfg, 0xfe0d)
	cfg = binary.BigEndian.AppendUint16(cfg, uint16(len(c)))
	cfg = append(cfg, c...)
	return tls.EncryptedClientHelloKey{Config: cfg, PrivateKey: priv.Bytes(), SendAsRetry: true}
}

func echList(keys ...tls.EncryptedClientHelloKey) []byte {
	var body []byte
	for _, k := range keys {
		body = append(body, k.Config...)
	}
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...)
}

type echServer struct {
	addr  string
	pool  *x509.CertPool
	mu    sync.Mutex
	names []string // server names the TLS stack saw (the inner name for an accepted ECH)
	conns int
}

func startECHServer(t *testing.T, keys ...tls.EncryptedClientHelloKey) *echServer {
	t.Helper()
	ca, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "echtest"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"inner.test", "ech.test"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &ca.PublicKey, ca)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	s := &echServer{pool: pool}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: ca}},
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			s.mu.Lock()
			s.names = append(s.names, h.ServerName)
			s.mu.Unlock()
			return nil, nil
		},
		EncryptedClientHelloKeys: keys,
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.addr = ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns++
			s.mu.Unlock()
			go func() {
				defer c.Close()
				_ = c.(*tls.Conn).Handshake()
			}()
		}
	}()
	return s
}

func (s *echServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.names...)
}

func echOptions(t *testing.T, s *echServer, list []byte) Options {
	t.Helper()
	keys := &ECHKeys{}
	keys.set(list)
	return Options{
		TLS: &tls.Config{ServerName: "inner.test", RootCAs: s.pool, MinVersion: tls.VersionTLS12},
		ECH: keys,
	}
}

func dialECH(o Options, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return o.DialTLS(ctx, "tcp", addr, net.Dialer{}, 5*time.Second)
}

// With the right key the handshake carries ECH: the server's TLS stack sees only the
// inner name, and a network observer would see only the outer one (ech.test).
func TestECHHandshakeIsAccepted(t *testing.T) {
	k := echKey(t, 7, "ech.test")
	s := startECHServer(t, k)
	c, err := dialECH(echOptions(t, s, echList(k)), s.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !c.(*tls.Conn).ConnectionState().ECHAccepted {
		t.Fatal("ECH was not accepted")
	}
	if got := s.seen(); len(got) != 1 || got[0] != "inner.test" {
		t.Fatalf("the server saw %v, want the inner name once", got)
	}
}

// A key that is out of date: the server answers with the current one, the client takes
// it, dials again and keeps it for the next connections.
func TestECHStaleKeyIsReplacedByRetryConfigs(t *testing.T) {
	oldK, newK := echKey(t, 1, "ech.test"), echKey(t, 2, "ech.test")
	s := startECHServer(t, newK)
	o := echOptions(t, s, echList(oldK))
	c, err := dialECH(o, s.addr)
	if err != nil {
		t.Fatalf("a stale key must be corrected by retry_configs: %v", err)
	}
	c.Close()
	if string(o.ECH.Get()) != string(echList(newK)) {
		t.Fatal("the new key was not kept")
	}
	s.mu.Lock()
	n := s.conns
	s.mu.Unlock()
	if n != 2 {
		t.Fatalf("%d connections, want the refused one and the retry", n)
	}
	c2, err := dialECH(o, s.addr) // now straight through
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
	s.mu.Lock()
	n = s.conns
	s.mu.Unlock()
	if n != 3 {
		t.Fatalf("%d connections after the next dial, want 3 (no second retry)", n)
	}
}

// A server that does not do ECH: the client refuses and never falls back to a clear name.
func TestECHRefusedWithoutFallbackToClearSNI(t *testing.T) {
	k := echKey(t, 7, "ech.test")
	s := startECHServer(t) // no ECH keys
	if c, err := dialECH(echOptions(t, s, echList(k)), s.addr); err == nil {
		c.Close()
		t.Fatal("connected without ECH")
	}
	for _, n := range s.seen() {
		if n == "inner.test" {
			t.Fatalf("the real name went out in the clear: %v", s.seen())
		}
	}
}

func TestParseECH(t *testing.T) {
	if k, err := ParseECH(""); err != nil || k != nil {
		t.Fatalf("empty: %v %v", k, err)
	}
	k, err := ParseECH("cloudflare")
	if err != nil || len(k.Get()) < 40 {
		t.Fatalf("cloudflare: %v", err)
	}
	for _, bad := range []string{"!!!", "AAAA", "cloudflare-ech.com"} {
		if _, err := ParseECH(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// the built-in key must be a well formed ECHConfigList (length prefix, version 0xfe0d) that names cloudflare-ech.com
	l := k.Get()
	if int(binary.BigEndian.Uint16(l)) != len(l)-2 || binary.BigEndian.Uint16(l[2:]) != 0xfe0d || !bytes.Contains(l, []byte("cloudflare-ech.com")) {
		t.Fatalf("the built-in Cloudflare key is not a valid ECHConfigList: %x", l)
	}
}
