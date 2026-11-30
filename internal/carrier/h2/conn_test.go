package h2

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"hstun/internal/h2wire"
)

// server is a Go HTTP/2 server (net/http's own, as hstun's exit uses).
func server(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.EnableHTTP2 = true
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func dial(t *testing.T, s *httptest.Server) *Conn {
	t.Helper()
	tc, err := tls.Dial("tcp", s.Listener.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if p := tc.ConnectionState().NegotiatedProtocol; p != "h2" {
		t.Fatalf("negotiated %q", p)
	}
	c, err := NewConn(tc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func echo(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 2 {
		http.Error(w, "not h2", 500)
		return
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if n := r.URL.Query().Get("n"); n != "" {
		k, _ := strconv.Atoi(n)
		b = bytes.Repeat([]byte{'x'}, k)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Len", strconv.Itoa(int(r.ContentLength)))
	_, _ = w.Write(b)
}

func do(c *Conn, ctx context.Context, method, url string, body []byte) (*http.Response, []byte, error) {
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, _ := http.NewRequestWithContext(ctx, method, url, rd)
	resp, err := c.RoundTrip(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp, b, err
}

func TestRequestsOverOneConnection(t *testing.T) {
	s := server(t, http.HandlerFunc(echo))
	c := dial(t, s)
	ctx := context.Background()
	big := make([]byte, 300<<10) // more than the server's initial windows: flow control
	_, _ = rand.Read(big)
	resp, got, err := do(c, ctx, "POST", s.URL+"/u", big)
	if err != nil || !bytes.Equal(got, big) || resp.Header.Get("X-Len") != strconv.Itoa(len(big)) {
		t.Fatalf("big POST: %v len=%d xlen=%s", err, len(got), resp.Header.Get("X-Len"))
	}
	if _, got, err = do(c, ctx, "GET", s.URL+"/g?n=9000000", nil); err != nil || len(got) != 9000000 {
		t.Fatalf("9 MB GET (window updates): %v %d", err, len(got))
	}
	if resp, got, err = do(c, ctx, "POST", s.URL+"/e", nil); err != nil || len(got) != 0 || resp.Header.Get("X-Len") != "0" {
		t.Fatalf("empty POST: %v %d %s", err, len(got), resp.Header.Get("X-Len"))
	}
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b := bytes.Repeat([]byte{byte(i)}, 1000+i*997)
			if _, got, err := do(c, ctx, "POST", s.URL+"/u", b); err != nil || !bytes.Equal(got, b) {
				errs <- fmt.Errorf("stream %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if c.Active() != 0 || !c.Usable() {
		t.Fatalf("after the requests: active=%d usable=%v", c.Active(), c.Usable())
	}
	if c.Wrote() < int64(len(big)) || c.Read() < 9000000 {
		t.Fatalf("counters: wrote %d read %d", c.Wrote(), c.Read())
	}
}

func TestCancelledRequestResetsOnlyItsStream(t *testing.T) {
	hold := make(chan struct{})
	s := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-hold:
			case <-r.Context().Done():
			}
			return
		}
		echo(w, r)
	}))
	defer close(hold)
	c := dial(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, _, err := do(c, ctx, "POST", s.URL+"/hold", nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("held body: %v", err)
	}
	if _, got, err := do(c, context.Background(), "POST", s.URL+"/u", []byte("still")); err != nil || string(got) != "still" {
		t.Fatalf("after a cancelled stream: %v %q", err, got)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	s2 := server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	c2 := dial(t, s2)
	if _, _, err := do(c2, ctx2, "POST", s2.URL+"/x", []byte("a")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("no answer: %v", err)
	}
	if c2.Active() != 0 {
		t.Fatalf("stream not forgotten: %d", c2.Active())
	}
}

func TestShutdownAndClosedConnection(t *testing.T) {
	s := server(t, http.HandlerFunc(echo))
	c := dial(t, s)
	if _, _, err := do(c, context.Background(), "POST", s.URL+"/u", []byte("a")); err != nil {
		t.Fatal(err)
	}
	c.Shutdown()
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("an idle connection did not close on Shutdown")
	}
	if _, _, err := do(c, context.Background(), "POST", s.URL+"/u", []byte("a")); !errors.Is(err, ErrRetry) {
		t.Fatalf("request on a closed connection: %v", err)
	}
}

// recordClient captures what the client writes (after TLS) on one connection.
func recordClient(t *testing.T, reqs func(c *Conn, url string)) []byte {
	t.Helper()
	var mu sync.Mutex
	var rec bytes.Buffer
	srv := &http.Server{Handler: http.HandlerFunc(echo)}
	h2s := &http2.Server{}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ts := httptest.NewUnstartedServer(http.HandlerFunc(echo))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	tlsCert := ts.TLS.Certificates[0]
	ts.Close()
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		tc := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{tlsCert}, NextProtos: []string{"h2"}})
		if tc.Handshake() != nil {
			return
		}
		h2s.ServeConn(recConn{Conn: tc, mu: &mu, buf: &rec}, &http2.ServeConnOpts{Handler: srv.Handler})
	}()
	tc, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewConn(tc)
	if err != nil {
		t.Fatal(err)
	}
	reqs(c, "https://page.test")
	c.Close()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	return append([]byte(nil), rec.Bytes()...)
}

type recConn struct {
	net.Conn
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (r recConn) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.mu.Lock()
	r.buf.Write(p[:n])
	r.mu.Unlock()
	return n, err
}

// chromeHeaders are the headers hstun's chrome profile gives a tunnel POST
// (carrier.WithBrowserHeaders plus the carrier's own), in Go's map order.
func chromeHeaders(h http.Header) {
	h.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36")
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set("Origin", "https://page.test")
	h.Set("Sec-Fetch-Dest", "empty")
	h.Set("Sec-Fetch-Mode", "cors")
	h.Set("Sec-Fetch-Site", "same-origin")
	h.Set("Sec-Ch-Ua", `"Chromium";v="158", "Not.A/Brand";v="24", "Google Chrome";v="158"`)
	h.Set("Sec-Ch-Ua-Mobile", "?0")
	h.Set("Sec-Ch-Ua-Platform", `"Linux"`)
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cookie", "sid=0123456789abcdef")
}

// The golden test: hstun's preface, SETTINGS, WINDOW_UPDATE, priority flags,
// pseudo-header and header order and HPACK representations equal the captured
// Chrome 158 connections (a new connection whose first request is a POST with
// a body, then requests on the kept connection).
func TestPrefaceAndHeadersMatchCapturedChrome(t *testing.T) {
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
		t.Fatal("no kept-connection sample (POST /kp0) in h2.hex")
	}
	raw := recordClient(t, func(c *Conn, url string) {
		for _, p := range []string{"/kp0", "/kg0", "/ke0"} {
			var body []byte
			method := "POST"
			switch p {
			case "/kp0":
				body = make([]byte, 1000)
			case "/kg0":
				method = "GET"
			}
			var rd io.Reader = http.NoBody
			if body != nil {
				rd = bytes.NewReader(body)
			}
			req, _ := http.NewRequest(method, url+p, rd)
			chromeHeaders(req.Header)
			if method == "GET" {
				req.Header.Del("Content-Type")
				req.Header.Del("Origin")
			}
			resp, err := c.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})
	got, err := h2wire.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// connection-level frames before the first HEADERS (SETTINGS ACK depends on timing)
	pre := func(c *h2wire.Conn) []string {
		var out []string
		for _, f := range c.Frames {
			if f.Type == http2.FrameHeaders {
				break
			}
			switch {
			case f.Type == http2.FrameSettings && !f.Flags.Has(http2.FlagSettingsAck):
				out = append(out, fmt.Sprint("SETTINGS", f.Settings))
			case f.Type == http2.FrameWindowUpdate:
				out = append(out, fmt.Sprint("WINDOW_UPDATE", f.Stream, f.Incr))
			case f.Type == http2.FramePriority:
				out = append(out, fmt.Sprint("PRIORITY", f.Stream, *f.Priority))
			}
		}
		return out
	}
	if a, b := fmt.Sprint(pre(ref)), fmt.Sprint(pre(got)); a != b {
		t.Errorf("preface frames\nchrome %s\nhstun  %s", a, b)
	}
	if len(got.Requests) < 3 || len(ref.Requests) < 3 {
		t.Fatalf("requests: chrome %d hstun %d", len(ref.Requests), len(got.Requests))
	}
	frameOf := func(c *h2wire.Conn, r *h2wire.Request) h2wire.Frame {
		for _, f := range c.Frames {
			if f.Request == r {
				return f
			}
		}
		return h2wire.Frame{}
	}
	for i := 0; i < 3; i++ {
		rr, gr := ref.Requests[i], got.Requests[i]
		if a, b := strings.Join(rr.Names(), " "), strings.Join(gr.Names(), " "); a != b {
			t.Errorf("request %d header order\nchrome %s\nhstun  %s", i, a, b)
		}
		if rr.EndStream != gr.EndStream || rr.Stream != gr.Stream {
			t.Errorf("request %d: chrome stream %d end %v, hstun stream %d end %v", i, rr.Stream, rr.EndStream, gr.Stream, gr.EndStream)
		}
		if a, b := fmt.Sprint(*frameOf(ref, rr).Priority), fmt.Sprint(*frameOf(got, gr).Priority); a != b {
			t.Errorf("request %d priority: chrome %s hstun %s", i, a, b)
		}
		for _, n := range []string{"accept", "accept-language", "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-platform", "content-length", "content-type", "priority", "accept-encoding", "referer", "origin", ":scheme", ":method", ":authority", ":path"} {
			if a, b := rr.Get(n), gr.Get(n); a != b {
				t.Errorf("request %d %s: chrome %q hstun %q", i, n, a, b)
			}
		}
		// HPACK: the same representation per field (the user-agent differs in length only: HeadlessChrome)
		ra, ga := h2wire.Representations(rr.Block), h2wire.Representations(gr.Block)
		if len(ra) != len(ga) {
			t.Errorf("request %d: %d HPACK fields, Chrome %d", i, len(ga), len(ra))
			continue
		}
		for j := range ra {
			if ra[j] != ga[j] {
				t.Errorf("request %d field %s: chrome %s hstun %s", i, rr.Fields[j].Name, ra[j], ga[j])
			}
		}
	}
}
