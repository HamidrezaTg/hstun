package ws_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"hstun/internal/carrier"
	"hstun/internal/carrier/ws"
	"hstun/internal/testutil"
)

// capturedUpgrade reads Chrome's upgrade request (scripts/capture-chrome-hello.sh -u).
func capturedUpgrade(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../profiles/chrome" + itoa(carrier.ChromeMajor) + "/ws-upgrade.txt")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSuffix(l, "\r")
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines = append(lines, l)
	}
	return lines
}

func itoa(n int) string {
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// rawServer is a TLS listener that records the raw request of the first
// connection and answers 404.
func rawServer(t *testing.T) (addr string, got <-chan []string) {
	t.Helper()
	certPath, keyPath := testutil.Cert(t)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	ch := make(chan []string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				var lines []string
				for {
					l, err := br.ReadString('\n')
					if err != nil {
						return
					}
					l = strings.TrimRight(l, "\r\n")
					if l == "" {
						break
					}
					lines = append(lines, l)
				}
				ch <- lines
				_, _ = io.WriteString(c, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
			}()
		}
	}()
	return l.Addr().String(), ch
}

func name(line string) string {
	if i := strings.IndexByte(line, ':'); i > 0 && !strings.HasPrefix(line, "GET ") {
		return line[:i]
	}
	return line
}

// Golden test: hstun's upgrade request has exactly the header lines of Chrome's,
// in Chrome's order and with Chrome's values; only Host, Origin, the key and the
// User-Agent (Chrome headless says "HeadlessChrome") are per connection.
func TestUpgradeMatchesCapturedChrome(t *testing.T) {
	want := capturedUpgrade(t)
	addr, got := rawServer(t)
	_, port, _ := net.SplitHostPort(addr)
	tc := &tls.Config{ServerName: "localhost", InsecureSkipVerify: true} // loopback test servers
	o := carrier.Options{Server: "localhost:" + port, Edges: carrier.NewEdges([]string{addr}), WSPath: "/ws", TLS: tc}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := ws.Dial(ctx, o); err == nil {
		t.Fatal("dial against a 404 succeeded")
	}
	var lines []string
	select {
	case lines = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	if len(lines) != len(want) {
		t.Fatalf("hstun sends %d lines, Chrome %d:\nhstun:  %q\nchrome: %q", len(lines), len(want), lines, want)
	}
	for i := range want {
		if name(lines[i]) != name(want[i]) {
			t.Errorf("line %d: hstun %q, Chrome %q", i, name(lines[i]), name(want[i]))
			continue
		}
		switch name(want[i]) {
		case "Sec-WebSocket-Key":
		case "Host":
			if lines[i] != "Host: localhost:"+port {
				t.Errorf("host line %q", lines[i])
			}
		case "Origin":
			if lines[i] != "Origin: https://localhost" {
				t.Errorf("origin line %q", lines[i])
			}
		case "User-Agent":
			if strings.Replace(want[i], "HeadlessChrome/", "Chrome/", 1) != lines[i] {
				t.Errorf("user agent: hstun %q, Chrome %q", lines[i], want[i])
			}
		default:
			if lines[i] != want[i] {
				t.Errorf("line %d: hstun %q, Chrome %q", i, lines[i], want[i])
			}
		}
	}
	if got := ws.UpgradeHeaders(o, "h.example:443", "/p", "k")[1]; got != "Host: h.example" {
		t.Errorf("port 443 must not appear in Host: %q", got)
	}
}

// nginxLike is a TLS reverse proxy in front of backend that hands the backend
// the Host without its port, as nginx's proxy_set_header Host $host does.
func nginxLike(t *testing.T, backend string) string {
	t.Helper()
	u, _ := url.Parse(backend)
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(u)
		h, _, err := net.SplitHostPort(r.In.Host)
		if err != nil {
			h = r.In.Host
		}
		r.Out.Host = h
	}}
	srv := httptest.NewUnstartedServer(rp)
	srv.EnableHTTP2 = false
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

func dialThrough(t *testing.T, front string) (net.Conn, error) {
	t.Helper()
	_, port, _ := net.SplitHostPort(front)
	tc := &tls.Config{ServerName: "localhost", InsecureSkipVerify: true} // loopback test servers
	o := carrier.Options{Server: "localhost:" + port, Edges: carrier.NewEdges([]string{front}), WSPath: "/ws", TLS: tc}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ws.Dial(ctx, o)
}

func echoOnce(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	msg := []byte("hello through the upgrade")
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != string(msg) {
		t.Fatalf("echo: %q %v", buf, err)
	}
}

// The Chrome upgrade (Origin without the port, permessage-deflate offered) works
// behind an nginx-like proxy that drops the port from Host, with hstun's handler
// and with a server that checks Origin strictly (coder/websocket's default); the
// server declines compression, so none is negotiated.
func TestUpgradeBehindNginxLikeProxy(t *testing.T) {
	var exts []string
	hstun := httptest.NewServer(ws.Handler(func(c net.Conn, r *http.Request) {
		defer c.Close()
		_, _ = io.Copy(c, c)
	}))
	defer hstun.Close()
	strict := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		nc := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
		defer nc.Close()
		_, _ = io.Copy(nc, nc)
	}))
	defer strict.Close()
	// Record what the server answered about extensions, at the front.
	for _, b := range []*httptest.Server{hstun, strict} {
		front := nginxLike(t, b.URL)
		c, err := dialThrough(t, front)
		if err != nil {
			t.Fatalf("%s: dial through the nginx-like proxy: %v", b.URL, err)
		}
		echoOnce(t, c)
		_ = c.Close()
	}
	// The server's answer to the offer: no Sec-WebSocket-Extensions.
	addr := strings.TrimPrefix(hstun.URL, "http://")
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	o := carrier.Options{}
	req := strings.Join(ws.UpgradeHeaders(o, addr, "/ws", "dGhlIHNhbXBsZSBub25jZQ=="), "\r\n") + "\r\n\r\n"
	if _, err := io.WriteString(raw, req); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", resp.StatusCode)
	}
	exts = resp.Header.Values("Sec-WebSocket-Extensions")
	if len(exts) != 0 {
		t.Fatalf("the server negotiated %q; it must decline compression", exts)
	}
}

// A server that accepts permessage-deflate must not get a compressed session: the
// dial fails instead (the client never compresses).
func TestUpgradeRefusesAServerThatCompresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionContextTakeover})
		if err == nil {
			c.CloseNow()
		}
	}))
	defer srv.Close()
	front := nginxLike(t, srv.URL)
	if c, err := dialThrough(t, front); err == nil {
		c.Close()
		t.Fatal("a session with a server that enabled compression came up")
	}
}
