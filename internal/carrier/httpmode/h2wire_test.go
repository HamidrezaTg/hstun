package httpmode

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/h2wire"
	"hstun/internal/proto"
	"hstun/internal/testutil"
)

type recordConn struct {
	net.Conn
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (r recordConn) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.mu.Lock()
	r.buf.Write(p[:n])
	r.mu.Unlock()
	return n, err
}

// The carriers' real requests (not hand-built ones) carry Chrome's HTTP/2
// preface and header layout. Golden: the Chrome 158 capture in
// profiles/chrome158/h2.hex (the "POST /kp0" connection: a new connection whose
// first request is a POST with a body), the same file the h2 package's golden
// test uses. The test runs the http and the chunk carrier against a recording
// server and compares, for the first connection, the preface frames
// (SETTINGS, WINDOW_UPDATE), then for every request the pseudo-header order,
// the priority flags and the order of the header names the capture also has;
// header names the capture lacks must come from a short allow-list of the
// carrier's own (the tunnel's session headers or cookies).
func TestCarrierRequestsMatchChromeH2Capture(t *testing.T) {
	samples, err := h2wire.ReadFile("../profiles/chrome158/h2.hex")
	if err != nil {
		t.Fatal(err)
	}
	var ref *h2wire.Conn
	for _, s := range samples {
		if strings.HasPrefix(s.Note, "POST /kp0") {
			if ref, err = h2wire.Parse(s.Raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	if ref == nil {
		t.Fatal("no POST /kp0 sample in h2.hex")
	}
	chromeNames := map[string]bool{}
	for _, r := range ref.Requests {
		for _, n := range r.Names() {
			chromeNames[n] = true
		}
	}
	// What the tunnel adds to a request beyond what a Chrome fetch of the sample page carries.
	allowedExtra := map[string]bool{"cookie": true, "x-sid": true, "x-cid": true, "x-seq": true, "x-ack": true, "x-mx": true, "x-req": true}

	for _, mode := range []string{"http", "chunk"} {
		t.Run(mode, func(t *testing.T) {
			key, _ := auth.Generate()
			kr, _ := auth.NewKeyring(key)
			path := "/q7x/h2"
			srv := NewServer(kr, Hooks{
				OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { defer c.Close(); _, _ = io.Copy(c, c) },
				IP:        func(*http.Request) string { return "127.0.0.1" },
				Allow:     func(string) bool { return true },
				Fail:      func(string) {},
				Path:      path,
			}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			handler := http.StripPrefix(path, srv.Handler())
			certPath, keyPath := testutil.Cert(t)
			cert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			var mu sync.Mutex
			var rec bytes.Buffer
			var first sync.Once
			h2s := &http2.Server{}
			go func() {
				for {
					raw, err := ln.Accept()
					if err != nil {
						return
					}
					go func() {
						tc := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}})
						if tc.Handshake() != nil || tc.ConnectionState().NegotiatedProtocol != "h2" {
							tc.Close()
							return
						}
						var c net.Conn = tc
						first.Do(func() { c = recordConn{Conn: tc, mu: &mu, buf: &rec} }) // only the first connection is recorded
						h2s.ServeConn(c, &http2.ServeConnOpts{Handler: handler})
					}()
				}
			}()
			tcfg, err := carrier.ClientTLS("localhost", "ca_file", certPath, "", false)
			if err != nil {
				t.Fatal(err)
			}
			o := carrier.Options{Server: ln.Addr().String(), SNI: "localhost", HTTPPath: path, TLS: tcfg, Fingerprint: "chrome", Chunk: mode == "chunk"}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			c, _, err := Dial(ctx, o, key, "h2wire")
			if err != nil {
				t.Fatal(err)
			}
			msg := []byte(strings.Repeat("h2wire-", 100))
			go func() { _, _ = c.Write(msg) }()
			got := make([]byte, len(msg))
			_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
			if _, err := io.ReadFull(c, got); err != nil {
				t.Fatal(err)
			}
			c.Close()
			time.Sleep(100 * time.Millisecond)
			mu.Lock()
			raw := append([]byte(nil), rec.Bytes()...)
			mu.Unlock()
			conn, err := h2wire.Parse(raw)
			if err != nil {
				t.Fatalf("parsing what the client sent: %v", err)
			}
			if len(conn.Requests) < 2 {
				t.Fatalf("only %d requests recorded", len(conn.Requests))
			}
			pre := func(c *h2wire.Conn) string {
				var out []string
				for _, f := range c.Frames {
					if f.Type == http2.FrameHeaders {
						break
					}
					switch {
					case f.Type == http2.FrameSettings && f.Settings != nil:
						out = append(out, fmt.Sprint("SETTINGS", f.Settings))
					case f.Type == http2.FrameWindowUpdate:
						out = append(out, fmt.Sprint("WINDOW_UPDATE", f.Stream, f.Incr))
					case f.Type == http2.FramePriority:
						out = append(out, fmt.Sprint("PRIORITY", f.Stream, *f.Priority))
					}
				}
				return strings.Join(out, " | ")
			}
			if a, b := pre(ref), pre(conn); a != b {
				t.Errorf("preface frames\nchrome %s\nhstun  %s", a, b)
			}
			chromePseudo := ref.Requests[0].Names()[:4]
			// Chrome's relative order of the names, from its POST.
			order := map[string]int{}
			for i, n := range ref.Requests[0].Names() {
				if _, ok := order[n]; !ok {
					order[n] = i
				}
			}
			frameOf := func(c *h2wire.Conn, r *h2wire.Request) h2wire.Frame {
				for _, f := range c.Frames {
					if f.Request == r {
						return f
					}
				}
				return h2wire.Frame{}
			}
			refPrio := fmt.Sprint(*frameOf(ref, ref.Requests[0]).Priority)
			for i, r := range conn.Requests {
				names := r.Names()
				t.Logf("request %d (stream %d): %s", i, r.Stream, strings.Join(names, " "))
				if len(names) < 4 || !slices.Equal(names[:4], chromePseudo) {
					t.Errorf("request %d pseudo-header order %v, chrome %v", i, names[:min(4, len(names))], chromePseudo)
				}
				if p := fmt.Sprint(*frameOf(conn, r).Priority); p != refPrio {
					t.Errorf("request %d priority %s, chrome %s", i, p, refPrio)
				}
				last := -1
				for _, n := range names {
					idx, ok := order[n]
					if !ok {
						if !allowedExtra[n] && !chromeNames[n] {
							t.Errorf("request %d: header %q is neither in the Chrome capture nor an allowed tunnel header", i, n)
						}
						continue
					}
					if idx < last {
						t.Errorf("request %d: header %q is out of Chrome's order (%v)", i, n, names)
					}
					last = idx
				}
			}
		})
	}
}
