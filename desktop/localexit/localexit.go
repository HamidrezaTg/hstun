// Package localexit runs a throwaway hstun exit on 127.0.0.1 for tests of
// the desktop core (go test, and the Windows CI smoke test through
// desktop/smokeexit): a self-signed certificate pinned in the pair code, a
// fresh secret, the SOCKS exit with private targets allowed (the test
// targets live on 127.0.0.1). Never for real use.
package localexit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"hstun/internal/auth"
	"hstun/internal/config"
	"hstun/internal/pair"
	"hstun/internal/server"
)

// Start runs the exit with its files in dir and returns its pair code and a stop function.
func Start(dir string, log *slog.Logger) (string, func(), error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	certPath, keyPath, spki, err := cert(dir)
	if err != nil {
		return "", nil, err
	}
	secret := filepath.Join(dir, "secret")
	k, err := auth.Generate()
	if err != nil {
		return "", nil, err
	}
	if err := auth.WriteKeyFile(secret, k); err != nil {
		return "", nil, err
	}
	cfg := &config.ServerFile{
		Server: config.ServerSection{
			Role: config.RoleExit, Listen: "127.0.0.1:0", TLSCert: certPath, TLSKey: keyPath,
			Carriers: []string{"ws", "http"}, WSPath: "/t/ws", HTTPPath: "/t/h", SecretFiles: []string{secret},
			MaxConns: 256, MaxSessionsPerKey: 16, MaxStreamsPerSession: 256, AuthFailPerMinPerIP: 50, IdleTimeout: "30s",
		},
		SocksExit: config.SocksExit{Enabled: true, DenyPrivate: false},
	}
	srv, err := server.New(cfg, log)
	if err != nil {
		return "", nil, err
	}
	if err := srv.Listen(); err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = srv.Serve(ctx) }()
	code := &pair.Code{Server: srv.Addr().String(), Carrier: "ws", WSPath: "/t/ws", HTTPPath: "/t/h", TLS: "spki", SPKI: spki, Secret: hex.EncodeToString(k)}
	return code.String(), func() { cancel(); wg.Wait() }, nil
}

func cert(dir string) (certPath, keyPath, spki string, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", "", err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", "", err
	}
	certPath, keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return "", "", "", err
	}
	c, _ := x509.ParseCertificate(der)
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return certPath, keyPath, hex.EncodeToString(sum[:]), nil
}
