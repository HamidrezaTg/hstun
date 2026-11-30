// Command hellotool captures and compares TLS ClientHellos.
//
//	hellotool serve -out DIR -n 24       a loopback HTTPS server that records the raw
//	                                     first record of every connection; driven by
//	                                     scripts/capture-chrome-hello.sh
//	hellotool hstun -fp chrome -n 24     hstun's own hellos (hex, one per line) on stdout
//	hellotool diff REF.hex [OTHER.hex]   the structural comparison table
//	hellotool h2serve -out FILE -n 8     a loopback HTTP/2 server that records what the
//	                                     client sends on every connection (SETTINGS,
//	                                     WINDOW_UPDATE, header order); driven by
//	                                     scripts/capture-chrome-h2.sh
//	hellotool h2show FILE                the readable form of an h2 sample file
//	hellotool upgrade -out FILE          a loopback HTTPS server whose page opens a
//	                                     same-origin WebSocket; writes the raw upgrade
//	                                     request (header order kept) to FILE; driven by
//	                                     scripts/capture-chrome-hello.sh -u
//
// It is a development tool: it is not part of the release and never dials
// anything but loopback.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hstun/internal/carrier"
	"hstun/internal/tlshello"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "hstun":
		err = dumpHstun(os.Args[2:])
	case "diff":
		err = diff(os.Args[2:])
	case "h2serve":
		err = h2serve(os.Args[2:])
	case "h2show":
		err = h2show(os.Args[2:])
	case "upgrade":
		err = upgrade(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hellotool:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: hellotool serve|hstun|diff|upgrade|h2serve|h2show ... (see the package comment)")
	os.Exit(2)
}

func diff(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("diff REF.hex [OTHER.hex]")
	}
	a, err := tlshello.ReadFile(args[0])
	if err != nil {
		return err
	}
	if len(args) == 1 {
		fmt.Print(tlshello.Report(filepath.Base(args[0]), a, "", nil))
		return nil
	}
	b, err := tlshello.ReadFile(args[1])
	if err != nil {
		return err
	}
	fmt.Print(tlshello.Report("ref", a, "other", b))
	if d := tlshello.Diff(a, b); len(d) > 0 {
		fmt.Printf("\n%d structural differences:\n%s\n", len(d), strings.Join(d, "\n"))
		os.Exit(3)
	}
	fmt.Println("\nno structural difference")
	return nil
}

// dumpHstun records n hellos of hstun's own client against a loopback listener.
func dumpHstun(args []string) error {
	fs := flag.NewFlagSet("hstun", flag.ExitOnError)
	fp := fs.String("fp", "chrome", "tls_fingerprint")
	n := fs.Int("n", 24, "number of hellos")
	sni := fs.String("sni", "www.example.org", "server name")
	_ = fs.Parse(args)
	tc, err := carrier.ClientTLS(*sni, "system", "", "", false)
	if err != nil {
		return err
	}
	o := carrier.Options{TLS: tc, Fingerprint: *fp, SNI: *sni}
	for i := 0; i < *n; i++ {
		rec, err := firstRecord(o)
		if err != nil {
			return err
		}
		fmt.Println(hex.EncodeToString(rec))
	}
	return nil
}

func firstRecord(o carrier.Options) ([]byte, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	got := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- nil
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		got <- readRecord(c)
	}()
	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { _, _ = o.Handshake(ctx, raw) }()
	rec := <-got
	if rec == nil {
		return nil, fmt.Errorf("no ClientHello")
	}
	return rec, nil
}

func readRecord(r io.Reader) []byte {
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil
	}
	body := make([]byte, binary.BigEndian.Uint16(hdr[3:]))
	if _, err := io.ReadFull(r, body); err != nil {
		return nil
	}
	return append(hdr, body...)
}

// teeConn hands the first TLS record read from the connection to onHello.
type teeConn struct {
	net.Conn
	buf     []byte
	done    bool
	onHello func([]byte)
}

func (c *teeConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if !c.done && n > 0 {
		c.buf = append(c.buf, p[:n]...)
		if len(c.buf) >= 5 {
			if need := 5 + int(binary.BigEndian.Uint16(c.buf[3:5])); len(c.buf) >= need {
				c.done = true
				c.onHello(append([]byte(nil), c.buf[:need]...))
				c.buf = nil
			}
		}
	}
	return n, err
}

type teeListener struct {
	net.Listener
	onHello func([]byte)
}

func (l teeListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &teeConn{Conn: c, onHello: l.onHello}, nil
}

// The page drives the browser through every connection type. Each request goes to
// its own host name so that no connection is reused; the server closes every
// connection after one response, so the second request to an r*/v* host is a new
// connection that can resume with the ticket of the first.
const page = `<!doctype html><meta charset="utf-8"><title>capture</title><script>
const N = %d;
const sleep = ms => new Promise(r => setTimeout(r, ms));
const get = async u => { try { await fetch(u, {mode: "no-cors", cache: "no-store"}); } catch (e) {} };
const ws = u => new Promise(r => { const w = new WebSocket(u); w.onerror = w.onclose = () => r(); setTimeout(r, 3000); });
(async () => {
  for (let i = 0; i < N; i++) await get("https://f" + i + ".test/x");
  for (let i = 0; i < N; i++) await ws("wss://w" + i + ".test/ws");
  for (let i = 0; i < N; i++) { await get("https://r" + i + ".test/a"); await sleep(150); await get("https://r" + i + ".test/b"); }
  for (let i = 0; i < N; i++) { await ws("wss://v" + i + ".test/ws"); await sleep(150); await ws("wss://v" + i + ".test/ws"); }
  await get("/done");
})();
</script>`

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	out := fs.String("out", ".", "directory for the .hex files")
	n := fs.Int("n", 24, "hellos per connection type")
	timeout := fs.Duration("timeout", 5*time.Minute, "give up after")
	header := fs.String("header", "", "comment line written at the top of every file")
	_ = fs.Parse(args)

	cert, spki, err := selfSigned()
	if err != nil {
		return err
	}
	var mu sync.Mutex
	kinds := map[string][]string{}
	onHello := func(rec []byte) {
		h, err := tlshello.Parse(rec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "unparsable first record:", err)
			return
		}
		kind := "other"
		switch {
		case h.SNI == "page.test":
			kind = "navigation"
		case strings.HasPrefix(h.SNI, "f"):
			kind = "fetch"
		case strings.HasPrefix(h.SNI, "w"):
			kind = "ws"
		case strings.HasPrefix(h.SNI, "r") && h.PSK:
			kind = "fetch-resumed"
		case strings.HasPrefix(h.SNI, "v") && h.PSK:
			kind = "ws-resumed"
		case strings.HasPrefix(h.SNI, "r") || strings.HasPrefix(h.SNI, "v"):
			kind = "first-of-pair"
		}
		mu.Lock()
		kinds[kind] = append(kinds[kind], hex.EncodeToString(rec))
		mu.Unlock()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	fmt.Printf("PORT=%d\nSPKI=%s\n", ln.Addr().(*net.TCPAddr).Port, spki)
	done := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	seen := map[byte]bool{}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Print the request headers of the first request of each kind (f, w, ...):
		// the Sec-CH-UA brand list and header values a browser of this version sends.
		mu.Lock()
		if k := r.Host[0]; !seen[k] {
			seen[k] = true
			keys := make([]string, 0, len(r.Header))
			for h := range r.Header {
				keys = append(keys, h)
			}
			sort.Strings(keys)
			fmt.Printf("request %s %s%s\n", r.Method, r.Host, r.URL.Path)
			for _, h := range keys {
				fmt.Printf("  %s: %s\n", h, strings.Join(r.Header[h], ", "))
			}
		}
		mu.Unlock()
		if r.Host == "page.test" && r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, page, *n)
			return
		}
		if r.URL.Path == "/done" {
			once.Do(func() { close(done) })
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.Error(w, "ok", http.StatusNotFound)
	})
	srv := &http.Server{Handler: mux, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}},
		ReadHeaderTimeout: 10 * time.Second, ErrorLog: nil}
	srv.SetKeepAlivesEnabled(false)
	go func() { _ = srv.Serve(tls.NewListener(teeListener{ln, onHello}, srv.TLSConfig)) }()
	select {
	case <-done:
	case <-time.After(*timeout):
		fmt.Fprintln(os.Stderr, "timeout: writing what was captured")
	}
	time.Sleep(300 * time.Millisecond)
	_ = srv.Close()
	mu.Lock()
	defer mu.Unlock()
	ks := make([]string, 0, len(kinds))
	for k := range kinds {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		fmt.Printf("%s: %d\n", k, len(kinds[k]))
		if k == "first-of-pair" || k == "other" || k == "navigation" {
			continue
		}
		body := ""
		if *header != "" {
			body = "# " + *header + "\n"
		}
		body += fmt.Sprintf("# %s: %d ClientHello records, hex, one per line\n", k, len(kinds[k])) + strings.Join(kinds[k], "\n") + "\n"
		if err := os.WriteFile(filepath.Join(*out, k+".hex"), []byte(body), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func selfSigned() (tls.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "page.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{"page.test", "*.test"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	leaf, _ := x509.ParseCertificate(der)
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, base64.StdEncoding.EncodeToString(sum[:]), nil
}

const upgradePage = `<!doctype html><meta charset="utf-8"><title>capture</title><script>
const w = new WebSocket("wss://" + location.host + "/ws");
w.onerror = w.onclose = () => fetch("/done").catch(() => {});
</script>`

// upgrade captures the raw WebSocket upgrade request of a browser, byte for byte
// (net/http would lose the header order), from a page on the same origin.
func upgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ExitOnError)
	out := fs.String("out", "ws-upgrade.txt", "file for the raw request")
	timeout := fs.Duration("timeout", time.Minute, "give up after")
	header := fs.String("header", "", "comment line written at the top of the file")
	_ = fs.Parse(args)
	cert, spki, err := selfSigned()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	fmt.Printf("PORT=%d\nSPKI=%s\n", ln.Addr().(*net.TCPAddr).Port, spki)
	conf := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	got := make(chan []byte, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				tc := tls.Server(c, conf)
				_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
				var raw []byte
				buf := make([]byte, 4096)
				for !strings.Contains(string(raw), "\r\n\r\n") {
					n, err := tc.Read(buf)
					raw = append(raw, buf[:n]...)
					if err != nil {
						return
					}
				}
				req := string(raw[:strings.Index(string(raw), "\r\n\r\n")+4])
				switch {
				case strings.HasPrefix(req, "GET /ws "):
					select {
					case got <- []byte(req):
					default:
					}
					_, _ = io.WriteString(tc, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				case strings.HasPrefix(req, "GET / "):
					_, _ = fmt.Fprintf(tc, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(upgradePage), upgradePage)
				default:
					_, _ = io.WriteString(tc, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
				}
			}(c)
		}
	}()
	select {
	case req := <-got:
		body := ""
		if *header != "" {
			body = "# " + *header + "\n"
		}
		body += "# the raw WebSocket upgrade request (same-origin page), CRLF line ends kept\n" + string(req)
		fmt.Print(string(req))
		return os.WriteFile(*out, []byte(body), 0o644)
	case <-time.After(*timeout):
		return fmt.Errorf("no upgrade request within %s", *timeout)
	}
}
