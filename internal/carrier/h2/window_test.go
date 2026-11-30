package h2

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// floodServer is an HTTP/2 server (a TLS terminator in the audit's model) that
// answers each request on streams with perStream bytes of DATA, ignoring our
// windows. It reports the RST_STREAM and GOAWAY codes it gets.
type floodServer struct {
	mu     sync.Mutex
	rst    map[uint32]http2.ErrCode
	goAway []http2.ErrCode
	done   chan struct{}
}

func startFlood(t *testing.T, sc net.Conn, perStream int) *floodServer {
	t.Helper()
	fs := &floodServer{rst: map[uint32]http2.ErrCode{}, done: make(chan struct{})}
	go func() {
		defer close(fs.done)
		pre := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(sc, pre); err != nil {
			return
		}
		var wmu sync.Mutex
		fr := http2.NewFramer(sc, sc)
		wmu.Lock()
		_ = fr.WriteSettings()
		wmu.Unlock()
		var hbuf bytes.Buffer
		enc := hpack.NewEncoder(&hbuf)
		for {
			f, err := fr.ReadFrame()
			if err != nil {
				return
			}
			switch f := f.(type) {
			case *http2.HeadersFrame:
				id := f.StreamID
				wmu.Lock()
				hbuf.Reset()
				_ = enc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
				_ = fr.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: hbuf.Bytes(), EndHeaders: true})
				wmu.Unlock()
				go func() {
					chunk := make([]byte, defaultFrameSize)
					for sent := 0; sent < perStream; sent += len(chunk) {
						wmu.Lock()
						err := fr.WriteData(id, false, chunk)
						wmu.Unlock()
						if err != nil {
							return
						}
					}
				}()
			case *http2.RSTStreamFrame:
				fs.mu.Lock()
				fs.rst[f.StreamID] = f.ErrCode
				fs.mu.Unlock()
			case *http2.GoAwayFrame:
				fs.mu.Lock()
				fs.goAway = append(fs.goAway, f.ErrCode)
				fs.mu.Unlock()
			}
		}
	}()
	return fs
}

func (c *Conn) buffered() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, s := range c.streams {
		n += s.buf.Len()
	}
	return n
}

// Audit F1 (hardening note): the client buffered any DATA for an open stream with
// no check against the windows it advertised, so a server or terminator that
// sends faster than the body is read grew the buffer without limit. A stream that
// goes past its 6 MB window is reset with FLOW_CONTROL_ERROR, a connection that
// goes past its 15 MB window is closed.
func TestReceiveWindowsEnforced(t *testing.T) {
	t.Run("stream", func(t *testing.T) {
		cc, sc := tcpPair(t)
		defer sc.Close()
		fs := startFlood(t, sc, 64<<20)
		c, err := NewConn(cc)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		req, _ := http.NewRequestWithContext(context.Background(), "GET", "https://x/d", nil)
		resp, err := c.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		deadline := time.Now().Add(5 * time.Second)
		for {
			fs.mu.Lock()
			code, ok := fs.rst[1]
			fs.mu.Unlock()
			if ok {
				if code != http2.ErrCodeFlowControl {
					t.Fatalf("stream reset with %v", code)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no reset; the client buffers %d bytes", c.buffered())
			}
			time.Sleep(10 * time.Millisecond)
		}
		if n := c.buffered(); n > chromeStreamWindow {
			t.Fatalf("buffered %d bytes, window %d", n, chromeStreamWindow)
		}
		if _, err := io.ReadAll(resp.Body); err == nil {
			t.Fatal("the body of a stream past its window read to the end without an error")
		}
	})
	t.Run("connection", func(t *testing.T) {
		cc, sc := tcpPair(t)
		defer sc.Close()
		startFlood(t, sc, chromeStreamWindow-defaultFrameSize) // each stream inside its window
		c, err := NewConn(cc)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for i := 0; i < 3; i++ { // 3 x 6 MB > 15 MB
			req, _ := http.NewRequestWithContext(context.Background(), "GET", "https://x/d", nil)
			resp, err := c.RoundTrip(req)
			if err != nil {
				break // the connection may already be gone
			}
			defer resp.Body.Close()
		}
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("connection not closed; the client buffers %d bytes", c.buffered())
		}
		// The GOAWAY (FLOW_CONTROL_ERROR) is best effort: closing a socket with unread
		// data sends a TCP reset that may discard it, so only the close is checked.
		c.mu.Lock()
		err = c.err
		c.mu.Unlock()
		if err == nil || !strings.Contains(err.Error(), "connection window") {
			t.Fatalf("connection closed with %v", err)
		}
	})
}

// tcpPair is a connected loopback TCP pair (net.Pipe has no buffer, and both
// ends here write before they read).
func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ch := make(chan net.Conn, 1)
	go func() {
		c, _ := l.Accept()
		ch <- c
	}()
	cc, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sc := <-ch
	if sc == nil {
		t.Fatal("accept failed")
	}
	return cc, sc
}
