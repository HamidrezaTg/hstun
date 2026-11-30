package desktop

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// httpProxy is a small local HTTP proxy: CONNECT for HTTPS and plain
// absolute-URI requests for HTTP, each carried through the core's SOCKS5
// proxy (so it uses exactly the tunnel's rules). Only for 127.0.0.1.
type httpProxy struct {
	l          net.Listener
	socks      string
	user, pass string // the SOCKS5's credentials, if it wants them
	wg         sync.WaitGroup
	mu         sync.Mutex
	conns      map[net.Conn]struct{}
}

func startHTTPProxy(listen, socks, user, pass string) (*httpProxy, error) {
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("http proxy: %w", err)
	}
	h := &httpProxy{l: l, socks: socks, user: user, pass: pass, conns: map[net.Conn]struct{}{}}
	h.wg.Add(1)
	go h.serve()
	return h, nil
}

func (h *httpProxy) Addr() net.Addr { return h.l.Addr() }

func (h *httpProxy) Close() {
	h.l.Close()
	h.mu.Lock()
	for c := range h.conns {
		c.Close()
	}
	h.mu.Unlock()
	h.wg.Wait()
}

func (h *httpProxy) track(c net.Conn, on bool) {
	h.mu.Lock()
	if on {
		h.conns[c] = struct{}{}
	} else {
		delete(h.conns, c)
	}
	h.mu.Unlock()
}

func (h *httpProxy) serve() {
	defer h.wg.Done()
	for {
		c, err := h.l.Accept()
		if err != nil {
			return
		}
		h.track(c, true)
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			defer h.track(c, false)
			defer c.Close()
			h.handle(c)
		}()
	}
}

func (h *httpProxy) handle(c net.Conn) {
	br := bufio.NewReader(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Minute))
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		_ = c.SetReadDeadline(time.Time{})
		if req.Method == http.MethodConnect {
			h.connect(c, br, req)
			return
		}
		if !h.forward(c, req) {
			return
		}
	}
}

func (h *httpProxy) connect(c net.Conn, br *bufio.Reader, req *http.Request) {
	up, err := dialSOCKSAuth(h.socks, req.Host, h.user, h.pass)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	h.track(up, true)
	defer h.track(up, false)
	defer up.Close()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, br); closeWrite(up); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, up); closeWrite(c); done <- struct{}{} }()
	<-done
	<-done
}

// forward sends one plain HTTP request upstream and its answer back; false ends the client connection.
func (h *httpProxy) forward(c net.Conn, req *http.Request) bool {
	if req.URL.Scheme != "http" || req.URL.Host == "" {
		_, _ = io.WriteString(c, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return false
	}
	host := req.URL.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		host = net.JoinHostPort(strings.Trim(host, "[]"), "80")
	}
	up, err := dialSOCKSAuth(h.socks, host, h.user, h.pass)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return true
	}
	h.track(up, true)
	defer h.track(up, false)
	defer up.Close()
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authorization")
	req.RequestURI = ""
	req.Close = true
	if err := req.Write(up); err != nil {
		return false
	}
	resp, err := http.ReadResponse(bufio.NewReader(up), req)
	if err != nil {
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return true
	}
	defer resp.Body.Close()
	// one request per client connection: simple, and browsers open another
	resp.Close = true
	_ = resp.Write(c)
	return false
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// dialSOCKS opens a connection to target ("host:port") through a SOCKS5 proxy without authentication.
func dialSOCKS(proxy, target string) (net.Conn, error) { return dialSOCKSAuth(proxy, target, "", "") }

// dialSOCKSAuth is dialSOCKS with username/password authentication (RFC 1929) when user is set.
func dialSOCKSAuth(proxy, target, user, pass string) (net.Conn, error) {
	host, ps, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(ps)
	if err != nil || port <= 0 || port > 65535 {
		return nil, errors.New("bad port")
	}
	c, err := net.DialTimeout("tcp", proxy, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	fail := func(e error) (net.Conn, error) { c.Close(); return nil, e }
	method := byte(0)
	if user != "" {
		method = 2
	}
	if _, err := c.Write([]byte{5, 1, method}); err != nil {
		return fail(err)
	}
	var b [4]byte
	if _, err := io.ReadFull(c, b[:2]); err != nil {
		return fail(err)
	}
	if b[0] != 5 || b[1] != method {
		return fail(errors.New("socks5: no acceptable method"))
	}
	if user != "" {
		if len(user) > 255 || len(pass) > 255 {
			return fail(errors.New("socks5: credentials too long"))
		}
		a := append([]byte{1, byte(len(user))}, user...)
		a = append(append(a, byte(len(pass))), pass...)
		if _, err := c.Write(a); err != nil {
			return fail(err)
		}
		if _, err := io.ReadFull(c, b[:2]); err != nil {
			return fail(err)
		}
		if b[1] != 0 {
			return fail(errors.New("socks5: authentication failed"))
		}
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		req = append(append(req, 1), ip.To4()...)
	} else if ip != nil {
		req = append(append(req, 4), ip.To16()...)
	} else {
		if len(host) > 255 {
			return fail(errors.New("socks5: name too long"))
		}
		req = append(append(req, 3, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := c.Write(req); err != nil {
		return fail(err)
	}
	if _, err := io.ReadFull(c, b[:4]); err != nil {
		return fail(err)
	}
	if b[1] != 0 {
		return fail(fmt.Errorf("socks5: connect failed (code %d)", b[1]))
	}
	var skip int
	switch b[3] {
	case 1:
		skip = 4
	case 4:
		skip = 16
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return fail(err)
		}
		skip = int(l[0])
	default:
		return fail(errors.New("socks5: bad reply"))
	}
	if _, err := io.CopyN(io.Discard, c, int64(skip+2)); err != nil {
		return fail(err)
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}
