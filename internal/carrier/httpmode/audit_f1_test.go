package httpmode

// Regression tests for the findings of audit report F1 (crypto and session
// protocol) and the overlapping ones of F2. Each one reproduced the finding
// before its fix.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/proto"
	"hstun/internal/testutil"
)

func auditServer(t *testing.T, kr *auth.Keyring, path string) *Server {
	t.Helper()
	return NewServer(kr, Hooks{
		OnSession: func(c net.Conn, _ *proto.ServerResult, _ string) { defer c.Close(); _, _ = io.Copy(c, c) },
		IP:        func(*http.Request) string { return "127.0.0.1" },
		Allow:     func(string) bool { return true },
		Fail:      func(string) {},
		Path:      path,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// auditTLS serves h over TLS and returns client options for it.
func auditTLS(t *testing.T, h http.Handler, path string) carrier.Options {
	t.Helper()
	certPath, keyPath := testutil.Cert(t)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(h)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	tc, err := carrier.ClientTLS("localhost", "ca_file", certPath, "", false)
	if err != nil {
		t.Fatal(err)
	}
	return carrier.Options{Server: strings.TrimPrefix(ts.URL, "https://"), SNI: "localhost", HTTPPath: path, TLS: tc, Fingerprint: "go"}
}

// F1-01: a TLS terminator without the key answered every /d itself with frames at
// sequence numbers the client would never reach, and the client kept all of them
// (1.6 GiB after 3 s). Now the reorder buffer is bounded by a window and a byte cap,
// and a session that keeps getting such frames ends as stuck.
func TestAuditClientRecvBufBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first uint64 // sequence number of the first forged frame
	}{
		{"far future", 1 << 40}, // outside the window
		{"inside window", 2},    // inside the window, never contiguous (seq 1 never comes): the byte cap
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, _ := auth.Generate()
			kr, _ := auth.NewKeyring(key)
			path := "/p"
			inner := http.StripPrefix(path, auditServer(t, kr, path).Handler())
			ctr := tc.first - 1
			var mu sync.Mutex
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, pathDown) {
					inner.ServeHTTP(w, r)
					return
				}
				var buf bytes.Buffer
				for i := 0; i < 4; i++ {
					mu.Lock()
					ctr++
					s := ctr
					mu.Unlock()
					var hd [12]byte
					binary.BigEndian.PutUint64(hd[:8], s)
					binary.BigEndian.PutUint32(hd[8:], downChunk)
					buf.Write(hd[:])
					buf.Write(make([]byte, downChunk))
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(buf.Bytes())
			})
			o := auditTLS(t, h, path)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			c, _, err := Dial(ctx, o, key, "victim")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			cc := c.(*clientConn)
			end := cc.EndInfo(8 * time.Second)
			cc.rmu.Lock()
			n, held := len(cc.recvBuf), cc.recvBytes
			cc.rmu.Unlock()
			t.Logf("client held %d chunks (%d KiB), session end: %+v", n, held>>10, end)
			if held > recvBufMax || n > downWindow {
				t.Fatalf("reorder buffer not bounded: %d chunks, %d bytes", n, held)
			}
			if end.Reason != carrier.EndStuckPoll {
				t.Fatalf("session should end as stuck, got %+v", end)
			}
		})
	}
}
