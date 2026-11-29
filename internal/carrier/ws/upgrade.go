package ws

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"hstun/internal/carrier"
)

// Chrome's WebSocket upgrade, header for header and in Chrome's order, as
// captured from Chrome 158 on a same-origin page (profiles/chrome158/ws-upgrade.txt):
//
//	GET /ws HTTP/1.1
//	Host, Connection: Upgrade, Pragma: no-cache, Cache-Control: no-cache,
//	User-Agent, Upgrade: websocket, Origin, Sec-WebSocket-Version: 13,
//	Accept-Encoding: gzip, deflate, br, zstd, Accept-Language,
//	Sec-WebSocket-Key, Sec-WebSocket-Extensions: permessage-deflate; client_max_window_bits
//
// net/http writes Host and User-Agent first and every other header sorted, so
// the order cannot be had from it. upgradeTransport is the http.RoundTripper
// coder/websocket dials with: it writes the request itself on the TLS
// connection and parses the answer with http.ReadResponse; on 101 the response
// body is the connection, which is what coder/websocket expects of a transport.
//
// Origin is "https://" + the host name without the port. A server that checks
// Origin against the Host it sees (coder/websocket's default check does, and
// nginx hands the server a Host without the port) accepts it on 443 and behind
// nginx; hstun servers since 0.5.0 accept any Origin. On another port it is
// what a page on the 443 site opening a WebSocket to that port sends.
//
// permessage-deflate is offered, as Chrome does, but never used: the client
// runs with compression disabled, so a server that accepted the offer would
// make the dial fail (coder/websocket refuses extensions it did not ask for),
// and hstun servers decline it (compressing ciphertext gains nothing, costs CPU,
// and compression of attacker-influenced data leaks lengths, CRIME-style).
type upgradeTransport struct {
	o    carrier.Options
	dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// chromeUpgrade reports whether the fingerprint profile is a Chrome one, whose
// upgrade request is Chrome's.
func chromeUpgrade(fp string) bool {
	switch fp {
	case "", carrier.FingerprintChrome, carrier.FingerprintChrome133, carrier.FingerprintChromeN:
		return true
	}
	return false
}

// UpgradeHeaders returns the upgrade request's header lines, in order, for
// host (host:port as dialed), path and the key (tests compare it with the capture).
func UpgradeHeaders(o carrier.Options, host, path, key string) []string {
	hostHdr := strings.TrimSuffix(host, ":443")
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if strings.Contains(name, ":") { // an IPv6 literal
		name = "[" + name + "]"
	}
	return []string{
		"GET " + path + " HTTP/1.1",
		"Host: " + hostHdr,
		"Connection: Upgrade",
		"Pragma: no-cache",
		"Cache-Control: no-cache",
		"User-Agent: " + o.UA(),
		"Upgrade: websocket",
		"Origin: https://" + name,
		"Sec-WebSocket-Version: 13",
		"Accept-Encoding: gzip, deflate, br, zstd",
		"Accept-Language: en-US,en;q=0.9",
		"Sec-WebSocket-Key: " + key,
		"Sec-WebSocket-Extensions: permessage-deflate; client_max_window_bits",
	}
}

func (t *upgradeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	key := req.Header.Get("Sec-WebSocket-Key")
	if key == "" || !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("ws: not an upgrade request")
	}
	ctx := req.Context()
	c, err := t.dial(ctx, "tcp", req.URL.Host)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	fail := func(err error) (*http.Response, error) {
		stop()
		_ = c.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	path := req.URL.RequestURI()
	raw := strings.Join(UpgradeHeaders(t.o, req.URL.Host, path, key), "\r\n") + "\r\n\r\n"
	if _, err := io.WriteString(c, raw); err != nil {
		return fail(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fail(fmt.Errorf("ws: upgrade response: %w", err))
	}
	if !stop() {
		return fail(ctx.Err())
	}
	_ = c.SetDeadline(time.Time{})
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body = closeBoth{resp.Body, c}
		return resp, nil
	}
	resp.Body = &upgraded{r: br, Conn: c}
	return resp, nil
}

// upgraded is the connection after a 101: reads drain what the response
// reader buffered first.
type upgraded struct {
	r *bufio.Reader
	net.Conn
}

func (u *upgraded) Read(p []byte) (int, error) { return u.r.Read(p) }

type closeBoth struct {
	io.ReadCloser
	c net.Conn
}

func (b closeBoth) Close() error {
	err := b.ReadCloser.Close()
	_ = b.c.Close()
	return err
}
