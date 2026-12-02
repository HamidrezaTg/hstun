package cfprobe

import (
	"crypto/tls"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"hstun/internal/cfprobe/responder"
	"hstun/internal/testutil"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

// startResponder serves the responder over TLS (h2 and http/1.1) on loopback
// and returns its address and the CA file.
func startResponder(t *testing.T) (addr, ca string) {
	t.Helper()
	cert, key := testutil.Cert(t)
	kp, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/hs/h/cfprobe/", responder.New(responder.Config{Prefix: "/hs/h/cfprobe", Keys: [][]byte{testKey}, ReqPerSec: 1000, PerIPConc: 64, MaxConc: 256}))
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{kp}, NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String(), cert
}

// cutProxy is a byte-exact path model: after up/down bytes in a direction (TLS
// handshake included) the rest of that direction is swallowed (reset=false) or
// the connection is reset (reset=true). A negative budget means no cut.
// conns counts accepted connections.
func cutProxy(t *testing.T, target string, up, down int, reset bool) (addr string, conns *atomic.Int64) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	conns = &atomic.Int64{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				s, err := net.Dial("tcp", target)
				if err != nil {
					c.Close()
					return
				}
				pump := func(dst, src net.Conn, budget int) {
					defer dst.Close()
					defer src.Close()
					buf := make([]byte, 4096)
					sent := 0
					for {
						n, err := src.Read(buf)
						if n > 0 {
							if budget >= 0 && sent+n > budget {
								fwd := budget - sent
								if fwd > 0 {
									dst.Write(buf[:fwd])
								}
								sent = budget
								if reset {
									for _, x := range []net.Conn{dst, src} {
										if tc, ok := x.(*net.TCPConn); ok {
											tc.SetLinger(0)
										}
									}
									return
								}
								// swallow the rest, keep draining
								for {
									if _, err := src.Read(buf); err != nil {
										return
									}
								}
							}
							if _, err := dst.Write(buf[:n]); err != nil {
								return
							}
							sent += n
						}
						if err != nil {
							return
						}
					}
				}
				go pump(s, c, up)
				pump(c, s, down)
			}()
		}
	}()
	return l.Addr().String(), conns
}

func testConfig(t *testing.T, edge, ca string) Config {
	return Config{
		Server: "localhost:443", Path: "/hs/h", Key: testKey,
		TLSVerify: "ca_file", CAFile: ca, Fingerprint: "chrome",
		Stall: 400 * time.Millisecond, Budget: 200 << 20, Resolution: 1024,
		MaxBytes: 256 << 10, QuickBytes: 128 << 10, Seed: 7,
	}
}

// edgeTester returns a tester whose every connection is dialed to edge.
func edgeTester(t *testing.T, edge, ca string, mut func(*Config)) *Tester {
	t.Helper()
	cfg := testConfig(t, edge, ca)
	cfg.Edges = []string{edge}
	cfg.Dial = edge
	if mut != nil {
		mut(&cfg)
	}
	tt, err := NewTester(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

func runWithEdge(t *testing.T, cfg Config, edge string) (*Record, error) {
	t.Helper()
	cfg.Dial = edge
	return Run(t.Context(), cfg)
}

func appendRaw(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(s)
	f.Close()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
