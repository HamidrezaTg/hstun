// Package h2 is a small HTTP/2 client for the http and chunk carriers. It does
// what x/net/http2's Transport cannot be told to do: open a connection exactly
// as Chrome does (the SETTINGS identifiers, values and order, the connection
// WINDOW_UPDATE, the priority flags on HEADERS, the pseudo-header and header
// order, HPACK with :path never indexed), as captured from Chrome 158
// (profiles/chrome158/h2.hex in package carrier). It carries the few request
// types of the carriers (POST and GET with small bodies, answered with bodies of
// at most a few hundred KB); it is not a general HTTP/2 client: no server push,
// no 100-continue, no trailers in requests.
//
// A Conn is one connection. It also counts what it wrote and read, so the chunk
// carrier can keep every TCP connection under the byte budget of a path that
// cuts long connections.
package h2

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// Chrome's connection settings (captured from Chrome 158, unchanged since about
// Chrome 106): in this order, then a WINDOW_UPDATE on stream 0.
var chromeSettings = []http2.Setting{
	{ID: http2.SettingHeaderTableSize, Val: 65536},
	{ID: http2.SettingEnablePush, Val: 0},
	{ID: http2.SettingInitialWindowSize, Val: 6291456},
	{ID: http2.SettingMaxHeaderListSize, Val: 262144},
}

const (
	chromeConnWindowIncr = 15663105 // the connection window becomes 15 MB (15728640)
	chromeStreamWindow   = 6291456
	// Chrome sends a fetch with priority u=1 (header "priority: u=1, i") and the
	// RFC 7540 priority flag: exclusive, on stream 0, weight 220.
	chromeFetchWeight = 220
	defaultWindow     = 65535
	defaultFrameSize  = 16384
	maxResponseHeader = 262144
)

// SettingsPayload is the SETTINGS frame payload Chrome sends, without the frame
// header; Chrome also offers it as its ALPS value for h2.
func SettingsPayload() []byte {
	var b []byte
	for _, s := range chromeSettings {
		b = append(b, byte(s.ID>>8), byte(s.ID), byte(s.Val>>24), byte(s.Val>>16), byte(s.Val>>8), byte(s.Val))
	}
	return b
}

// headerOrder is where Chrome puts each regular header of a fetch or XHR
// (captured); a header that is not in the list goes after the known ones,
// before priority, sorted by name.
var headerOrder = map[string]int{}

func init() {
	for i, h := range []string{
		"content-length", "pragma", "cache-control", "sec-ch-ua-platform", "user-agent", "sec-ch-ua", "content-type",
		"sec-ch-ua-mobile", "accept", "origin", "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "referer",
		"accept-encoding", "accept-language", "cookie",
	} {
		headerOrder[h] = i
	}
	headerOrder["priority"] = 1000
}

// Connection-specific headers HTTP/2 forbids (RFC 9113 8.2.2).
var hopHeaders = map[string]bool{"connection": true, "keep-alive": true, "proxy-connection": true, "transfer-encoding": true, "upgrade": true, "host": true, "te": true}

// ErrRetry is returned for a request that never reached the server: the
// connection was going away or closed before its stream started. The caller
// may send it on another connection.
var ErrRetry = errors.New("h2: connection is going away")

// Conn is one client connection.
type Conn struct {
	nc net.Conn
	bw *bufio.Writer
	fr *http2.Framer

	wmu  sync.Mutex // writes; also orders HPACK encoding with the writes
	hbuf bytes.Buffer
	henc *hpack.Encoder

	mu        sync.Mutex
	cond      *sync.Cond // send window changes, stream ends
	streams   map[uint32]*stream
	nextID    uint32
	goAway    bool
	closed    bool
	err       error
	maxConc   uint32
	sendWin   int64 // connection send window
	initWin   int64 // peer's initial stream window
	maxFrame  uint32
	recvAcked int64 // bytes consumed from the connection window, not yet given back
	recvWin   int64 // what the server may still send on the connection (our receive window)
	idleAt    time.Time
	done      chan struct{}

	wrote atomic.Int64 // bytes written to the connection (after TLS)
	read  atomic.Int64
}

type stream struct {
	id      uint32
	sendWin int64
	resp    chan *http.Response // the response headers, once
	gotResp bool
	start   time.Time

	// body
	buf       bytes.Buffer
	ended     bool
	rerr      error
	recvAcked int64
	recvWin   int64 // what the server may still send on this stream
	finished  bool  // removed from the connection
}

// countingConn counts the bytes that pass the TLS connection.
type countingConn struct {
	net.Conn
	c *Conn
}

func (cc countingConn) Write(p []byte) (int, error) {
	n, err := cc.Conn.Write(p)
	cc.c.wrote.Add(int64(n))
	return n, err
}

func (cc countingConn) Read(p []byte) (int, error) {
	n, err := cc.Conn.Read(p)
	cc.c.read.Add(int64(n))
	return n, err
}

// NewConn starts HTTP/2 on nc (a TLS connection that negotiated h2): it writes
// Chrome's preface at once, without waiting for the server's SETTINGS, as
// Chrome does, and starts the reader.
func NewConn(nc net.Conn) (*Conn, error) {
	c := &Conn{
		nc: nc, streams: map[uint32]*stream{}, nextID: 1, maxConc: 100, sendWin: defaultWindow, recvWin: defaultWindow + chromeConnWindowIncr,
		initWin: defaultWindow, maxFrame: defaultFrameSize, idleAt: time.Now(), done: make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	cc := countingConn{Conn: nc, c: c}
	c.bw = bufio.NewWriterSize(cc, 32<<10)
	c.fr = http2.NewFramer(c.bw, bufio.NewReaderSize(cc, 32<<10))
	c.fr.ReadMetaHeaders = hpack.NewDecoder(65536, nil)
	c.fr.MaxHeaderListSize = maxResponseHeader
	c.fr.SetMaxReadFrameSize(defaultFrameSize) // Chrome does not raise MAX_FRAME_SIZE
	c.henc = hpack.NewEncoder(&c.hbuf)
	c.wmu.Lock()
	_, err := c.bw.WriteString(http2.ClientPreface)
	if err == nil {
		err = c.fr.WriteSettings(chromeSettings...)
	}
	if err == nil {
		err = c.fr.WriteWindowUpdate(0, chromeConnWindowIncr)
	}
	if err == nil {
		err = c.bw.Flush()
	}
	c.wmu.Unlock()
	if err != nil {
		return nil, err
	}
	go c.readLoop()
	return c, nil
}

// Wrote and Read are the bytes written to and read from the connection so far
// (HTTP/2 framing, inside TLS).
func (c *Conn) Wrote() int64 { return c.wrote.Load() }
func (c *Conn) Read() int64  { return c.read.Load() }

// Usable reports whether the connection can still take requests (it is not
// closed or going away); Full says whether it can take one now.
func (c *Conn) Usable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.goAway && !c.closed && c.nextID < 1<<31-1
}

// Full reports whether the server's MAX_CONCURRENT_STREAMS is reached.
func (c *Conn) Full() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return uint32(len(c.streams)) >= c.maxConc
}

// Active is the number of streams in flight.
func (c *Conn) Active() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.streams)
}

// IdleFor is how long the connection has had no stream (0 while it has one).
func (c *Conn) IdleFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.streams) > 0 {
		return 0
	}
	return time.Since(c.idleAt)
}

// Waiting is how long the oldest stream in flight has waited for its
// response headers (0 if none waits).
func (c *Conn) Waiting() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var w time.Duration
	for _, s := range c.streams {
		if !s.gotResp {
			w = max(w, time.Since(s.start))
		}
	}
	return w
}

// Done is closed when the connection is closed.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close closes the connection; streams in flight fail.
func (c *Conn) Close() error {
	c.fail(errors.New("h2: connection closed"))
	return nil
}

// Shutdown lets the streams in flight finish and closes the connection then;
// no new streams start.
func (c *Conn) Shutdown() {
	c.mu.Lock()
	c.goAway = true
	idle := len(c.streams) == 0
	c.mu.Unlock()
	if idle {
		c.Close()
	}
}

func (c *Conn) fail(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed, c.err = true, err
	for id, s := range c.streams {
		if s.rerr == nil && !s.ended { // a complete answer can still be read
			s.rerr = err
		}
		s.finished = true
		s.signal()
		delete(c.streams, id)
	}
	c.cond.Broadcast()
	close(c.done)
	c.mu.Unlock()
	_ = c.nc.Close()
}

// RoundTrip sends one request on the connection.
func (c *Conn) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		b, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		body = b
	}
	fields := requestFields(req, len(body))

	// The stream id is taken, and the block encoded and written, under the write
	// lock: ids must rise on the wire, and HPACK state follows the order of the blocks.
	c.wmu.Lock()
	c.mu.Lock()
	if c.closed || c.goAway || uint32(len(c.streams)) >= c.maxConc {
		c.mu.Unlock()
		c.wmu.Unlock()
		return nil, ErrRetry
	}
	s := &stream{id: c.nextID, sendWin: c.initWin, recvWin: chromeStreamWindow, resp: make(chan *http.Response, 1), start: time.Now()}
	c.nextID += 2
	c.streams[s.id] = s
	c.mu.Unlock()
	block := c.encode(fields)
	err := c.writeHeaders(s.id, block, len(body) == 0)
	if err == nil && len(body) == 0 {
		err = c.bw.Flush()
	}
	c.wmu.Unlock()
	if err == nil && len(body) > 0 {
		err = c.writeBody(ctx, s, body)
	}
	if err != nil {
		c.endStream(s, err, true)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	select {
	case r := <-s.resp:
		if r == nil {
			c.mu.Lock()
			e := s.rerr
			c.mu.Unlock()
			return nil, e
		}
		r.Request = req
		r.Body = &bodyReader{c: c, s: s, ctx: ctx}
		return decode(r)
	case <-ctx.Done():
		c.endStream(s, ctx.Err(), true)
		return nil, ctx.Err()
	}
}

// requestFields puts the request in Chrome's order: :method :authority :scheme
// :path, then the headers in Chrome's order. A POST always carries
// content-length (0 without a body), a GET none.
func requestFields(req *http.Request, n int) []hpack.HeaderField {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	path := req.URL.RequestURI()
	f := []hpack.HeaderField{{Name: ":method", Value: req.Method}, {Name: ":authority", Value: host}, {Name: ":scheme", Value: "https"}, {Name: ":path", Value: path}}
	var regular []hpack.HeaderField
	if n > 0 || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
		regular = append(regular, hpack.HeaderField{Name: "content-length", Value: strconv.Itoa(n)})
	}
	hasPriority := false
	for k, vs := range req.Header {
		name := strings.ToLower(k)
		if hopHeaders[name] || name == "content-length" {
			continue
		}
		if name == "priority" {
			hasPriority = true
		}
		if name == "cookie" && len(vs) > 1 {
			vs = []string{strings.Join(vs, "; ")} // Chrome sends one cookie field
		}
		for _, v := range vs {
			regular = append(regular, hpack.HeaderField{Name: name, Value: v})
		}
	}
	if !hasPriority {
		regular = append(regular, hpack.HeaderField{Name: "priority", Value: "u=1, i"})
	}
	if req.Header.Get("Referer") == "" {
		// a fetch from the site's own page
		regular = append(regular, hpack.HeaderField{Name: "referer", Value: "https://" + host + "/"})
	}
	if req.Header.Get("Accept-Encoding") == "" {
		regular = append(regular, hpack.HeaderField{Name: "accept-encoding", Value: AcceptEncoding})
	}
	rank := func(name string) int {
		if r, ok := headerOrder[name]; ok {
			return r
		}
		return 500
	}
	sort.SliceStable(regular, func(i, j int) bool {
		ri, rj := rank(regular[i].Name), rank(regular[j].Name)
		if ri != rj {
			return ri < rj
		}
		if ri == 500 {
			return regular[i].Name < regular[j].Name
		}
		return false
	})
	return append(f, regular...)
}

// encode codes a header block as Chrome does: every field indexed or added to
// the dynamic table, except :path, which is a literal that is never added
// (Chrome's encoder treats it as unlikely to repeat). Strings use Huffman
// coding when that is shorter. Called with wmu held.
func (c *Conn) encode(fields []hpack.HeaderField) []byte {
	c.hbuf.Reset()
	for _, f := range fields {
		if f.Name == ":path" && f.Value != "/" && f.Value != "/index.html" {
			b := c.hbuf.AvailableBuffer()
			b = append(b, 0x04) // literal without indexing, name = static index 4 (:path)
			b = appendString(b, f.Value)
			c.hbuf.Write(b)
			continue
		}
		_ = c.henc.WriteField(f)
	}
	return append([]byte(nil), c.hbuf.Bytes()...)
}

func appendString(b []byte, s string) []byte {
	if l := hpack.HuffmanEncodeLength(s); l < uint64(len(s)) {
		b = appendInt(b, 7, 0x80, l)
		return hpack.AppendHuffmanString(b, s)
	}
	b = appendInt(b, 7, 0, uint64(len(s)))
	return append(b, s...)
}

func appendInt(b []byte, prefix uint, first byte, v uint64) []byte {
	m := uint64(1)<<prefix - 1
	if v < m {
		return append(b, first|byte(v))
	}
	b = append(b, first|byte(m))
	v -= m
	for v >= 128 {
		b = append(b, byte(v&0x7f|0x80))
		v >>= 7
	}
	return append(b, byte(v))
}

// writeHeaders writes HEADERS (and CONTINUATION if the block is larger than a
// frame) with Chrome's priority flag. Called with wmu held.
func (c *Conn) writeHeaders(id uint32, block []byte, endStream bool) error {
	c.mu.Lock()
	maxFrame := int(c.maxFrame)
	c.mu.Unlock()
	first := block
	if len(first) > maxFrame-5 {
		first = block[:maxFrame-5]
	}
	rest := block[len(first):]
	err := c.fr.WriteHeaders(http2.HeadersFrameParam{
		StreamID: id, BlockFragment: first, EndStream: endStream, EndHeaders: len(rest) == 0,
		Priority: http2.PriorityParam{StreamDep: 0, Exclusive: true, Weight: chromeFetchWeight - 1},
	})
	for err == nil && len(rest) > 0 {
		n := min(len(rest), maxFrame)
		err = c.fr.WriteContinuation(id, n == len(rest), rest[:n])
		rest = rest[n:]
	}
	return err
}

// writeBody sends the body in DATA frames as the flow-control windows allow.
func (c *Conn) writeBody(ctx context.Context, s *stream, body []byte) error {
	stop := context.AfterFunc(ctx, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer stop()
	for len(body) > 0 {
		c.mu.Lock()
		for !c.closed && !s.finished && ctx.Err() == nil && (c.sendWin <= 0 || s.sendWin <= 0) {
			c.cond.Wait()
		}
		if c.closed {
			c.mu.Unlock()
			return c.err
		}
		if s.finished {
			e := s.rerr
			c.mu.Unlock()
			return e
		}
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return err
		}
		n := int64(len(body))
		n = min(n, c.sendWin, s.sendWin, int64(c.maxFrame))
		c.sendWin -= n
		s.sendWin -= n
		c.mu.Unlock()
		last := int(n) == len(body)
		c.wmu.Lock()
		err := c.fr.WriteData(s.id, last, body[:n])
		if err == nil && (last || c.bw.Buffered() >= 16<<10) {
			err = c.bw.Flush()
		}
		c.wmu.Unlock()
		if err != nil {
			return err
		}
		body = body[n:]
	}
	return nil
}

// endStream forgets a stream; with reset, the server is told (RST_STREAM CANCEL).
func (c *Conn) endStream(s *stream, err error, reset bool) {
	code := http2.ErrCodeCancel
	if !reset {
		code = http2.ErrCodeNo
	}
	c.endStreamCode(s, err, code)
}

// endStreamCode is endStream with the RST_STREAM code (ErrCodeNo: no reset).
func (c *Conn) endStreamCode(s *stream, err error, code http2.ErrCode) {
	reset := code != http2.ErrCodeNo
	c.mu.Lock()
	if s.finished {
		c.mu.Unlock()
		return
	}
	s.finished = true
	if s.rerr == nil {
		s.rerr = err
	}
	s.signal()
	delete(c.streams, s.id)
	if len(c.streams) == 0 {
		c.idleAt = time.Now()
	}
	shut := c.goAway && len(c.streams) == 0
	closed := c.closed
	c.cond.Broadcast()
	c.mu.Unlock()
	if reset && !closed {
		c.wmu.Lock()
		if c.fr.WriteRSTStream(s.id, code) == nil {
			_ = c.bw.Flush()
		}
		c.wmu.Unlock()
	}
	if shut {
		c.Close()
	}
}

func (c *Conn) readLoop() {
	err := c.readFrames()
	c.fail(err)
}

func (c *Conn) readFrames() error {
	for {
		f, err := c.fr.ReadFrame()
		if err != nil {
			return err
		}
		switch f := f.(type) {
		case *http2.SettingsFrame:
			if f.IsAck() {
				continue
			}
			if err := c.applySettings(f); err != nil {
				return err
			}
			c.wmu.Lock()
			if err := c.fr.WriteSettingsAck(); err == nil {
				_ = c.bw.Flush()
			}
			c.wmu.Unlock()
		case *http2.WindowUpdateFrame:
			c.mu.Lock()
			if f.StreamID == 0 {
				c.sendWin += int64(f.Increment)
			} else if s := c.streams[f.StreamID]; s != nil {
				s.sendWin += int64(f.Increment)
			}
			c.cond.Broadcast()
			c.mu.Unlock()
		case *http2.PingFrame:
			if !f.IsAck() {
				c.wmu.Lock()
				if err := c.fr.WritePing(true, f.Data); err == nil {
					_ = c.bw.Flush()
				}
				c.wmu.Unlock()
			}
		case *http2.GoAwayFrame:
			c.mu.Lock()
			c.goAway = true
			for id, s := range c.streams {
				if id > f.LastStreamID {
					s.rerr, s.finished = ErrRetry, true
					delete(c.streams, id)
					s.signal()
				}
			}
			idle := len(c.streams) == 0
			c.cond.Broadcast()
			c.mu.Unlock()
			if idle {
				return ErrRetry
			}
		case *http2.MetaHeadersFrame:
			if err := c.onHeaders(f); err != nil {
				return err
			}
		case *http2.DataFrame:
			if err := c.onData(f); err != nil {
				return err
			}
		case *http2.RSTStreamFrame:
			c.mu.Lock()
			s := c.streams[f.StreamID]
			c.mu.Unlock()
			if s != nil {
				err := fmt.Errorf("h2: stream reset by the server (%v)", f.ErrCode)
				c.mu.Lock()
				if s.rerr == nil {
					s.rerr = err
				}
				c.mu.Unlock()
				c.endStream(s, err, false)
			}
		case *http2.PushPromiseFrame:
			return errors.New("h2: server push although it is disabled")
		}
	}
}

func (c *Conn) applySettings(f *http2.SettingsFrame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return f.ForeachSetting(func(s http2.Setting) error {
		switch s.ID {
		case http2.SettingMaxConcurrentStreams:
			c.maxConc = s.Val
		case http2.SettingInitialWindowSize:
			if s.Val > 1<<31-1 {
				return errors.New("h2: bad initial window size")
			}
			delta := int64(s.Val) - c.initWin
			c.initWin = int64(s.Val)
			for _, st := range c.streams {
				st.sendWin += delta
			}
			c.cond.Broadcast()
		case http2.SettingMaxFrameSize:
			if s.Val < 16384 || s.Val > 1<<24-1 {
				return errors.New("h2: bad max frame size")
			}
			c.maxFrame = s.Val
		case http2.SettingHeaderTableSize:
			go func(v uint32) { // the encoder belongs to the writers
				c.wmu.Lock()
				c.henc.SetMaxDynamicTableSizeLimit(v)
				c.wmu.Unlock()
			}(s.Val)
		}
		return nil
	})
}

func (c *Conn) onHeaders(f *http2.MetaHeadersFrame) error {
	c.mu.Lock()
	s := c.streams[f.StreamID]
	trailers := s != nil && s.gotResp
	c.mu.Unlock()
	if s == nil {
		return nil // a stream we gave up
	}
	if trailers {
		if f.StreamEnded() {
			c.bodyEnd(s, io.EOF)
		}
		return nil
	}
	status, err := strconv.Atoi(f.PseudoValue("status"))
	if err != nil {
		c.endStream(s, errors.New("h2: response without status"), true)
		return nil
	}
	if status >= 100 && status < 200 {
		return nil // an interim answer
	}
	h := http.Header{}
	for _, hf := range f.RegularFields() {
		k := textproto.CanonicalMIMEHeaderKey(hf.Name)
		h[k] = append(h[k], hf.Value)
	}
	r := &http.Response{
		Status: strconv.Itoa(status) + " " + http.StatusText(status), StatusCode: status,
		Proto: "HTTP/2.0", ProtoMajor: 2, Header: h, ContentLength: -1,
	}
	if cl := h.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			r.ContentLength = n
		}
	}
	if f.StreamEnded() && r.ContentLength < 0 {
		r.ContentLength = 0
	}
	c.mu.Lock()
	if s.gotResp { // the stream ended meanwhile (signal)
		c.mu.Unlock()
		return nil
	}
	s.gotResp = true
	s.resp <- r // buffered, and the only send: gotResp is set under mu
	c.mu.Unlock()
	if f.StreamEnded() {
		c.bodyEnd(s, io.EOF)
	}
	return nil
}

// onData buffers a DATA frame for its stream. The server must stay inside the
// windows we advertised (6 MB per stream, 15 MB per connection): a terminator that
// sends more than that would otherwise grow the buffers without limit. Going past
// the connection window ends the connection (FLOW_CONTROL_ERROR), past a stream's
// window ends that stream.
func (c *Conn) onData(f *http2.DataFrame) error {
	n := int64(f.Header().Length) // padding counts against the window too
	c.mu.Lock()
	if n > c.recvWin {
		c.mu.Unlock()
		c.wmu.Lock()
		if c.fr.WriteGoAway(0, http2.ErrCodeFlowControl, nil) == nil {
			_ = c.bw.Flush()
		}
		c.wmu.Unlock()
		return errors.New("h2: the server sent past the connection window")
	}
	c.recvWin -= n
	c.recvAcked += n
	s := c.streams[f.StreamID]
	var over *stream
	if s != nil && !s.ended {
		if n > s.recvWin {
			over = s
		} else {
			s.recvWin -= n
			s.buf.Write(f.Data())
			// the padding (and its length byte) is given back at once
			s.recvAcked += n - int64(len(f.Data()))
			if f.StreamEnded() {
				s.ended = true
			}
		}
	}
	c.cond.Broadcast()
	c.mu.Unlock()
	if over != nil {
		err := errors.New("h2: the server sent past the stream window")
		c.mu.Lock()
		if over.rerr == nil {
			over.rerr = err
		}
		c.mu.Unlock()
		c.endStreamCode(over, err, http2.ErrCodeFlowControl)
		c.giveBack(nil, 0)
		return nil
	}
	if s == nil || s.ended {
		c.giveBack(nil, 0)
	}
	return nil
}

// bodyEnd marks the end of a stream's body (io.EOF or an error).
func (c *Conn) bodyEnd(s *stream, err error) {
	c.mu.Lock()
	s.ended = true
	if err != io.EOF && s.rerr == nil {
		s.rerr = err
	}
	c.cond.Broadcast()
	c.mu.Unlock()
}

// giveBack returns consumed bytes to the windows as Chrome does: a
// WINDOW_UPDATE once half of a window has been used.
func (c *Conn) giveBack(s *stream, n int64) {
	var connIncr, streamIncr uint32
	c.mu.Lock()
	if s != nil {
		s.recvAcked += n
		if s.recvAcked >= chromeStreamWindow/2 && !s.ended {
			streamIncr, s.recvAcked = uint32(s.recvAcked), 0
			s.recvWin += int64(streamIncr)
		}
	}
	if c.recvAcked >= (defaultWindow+chromeConnWindowIncr)/2 {
		connIncr, c.recvAcked = uint32(c.recvAcked), 0
		c.recvWin += int64(connIncr)
	}
	closed := c.closed
	c.mu.Unlock()
	if closed || (connIncr == 0 && streamIncr == 0) {
		return
	}
	c.wmu.Lock()
	if connIncr > 0 {
		_ = c.fr.WriteWindowUpdate(0, connIncr)
	}
	if streamIncr > 0 {
		_ = c.fr.WriteWindowUpdate(s.id, streamIncr)
	}
	_ = c.bw.Flush()
	c.wmu.Unlock()
}

// signal ends a wait for the response headers that will not come. Called with mu held.
func (s *stream) signal() {
	if !s.gotResp {
		s.gotResp = true
		s.resp <- nil
	}
}

type bodyReader struct {
	c    *Conn
	s    *stream
	ctx  context.Context
	once sync.Once
	stop func() bool
}

func (b *bodyReader) Read(p []byte) (int, error) {
	c, s := b.c, b.s
	b.once.Do(func() {
		b.stop = context.AfterFunc(b.ctx, func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
	})
	c.mu.Lock()
	for s.buf.Len() == 0 && !s.ended && s.rerr == nil && !c.closed && b.ctx.Err() == nil {
		c.cond.Wait()
	}
	if s.buf.Len() > 0 {
		n, _ := s.buf.Read(p)
		c.mu.Unlock()
		c.giveBack(s, int64(n))
		return n, nil
	}
	var err error
	switch {
	case s.rerr != nil:
		err = s.rerr
	case s.ended:
		err = io.EOF
	case b.ctx.Err() != nil:
		err = b.ctx.Err()
	default:
		err = c.err
	}
	c.mu.Unlock()
	if err == io.EOF {
		c.endStream(s, nil, false)
	} else {
		c.endStream(s, err, true)
	}
	return 0, err
}

func (b *bodyReader) Close() error {
	if b.stop != nil {
		b.stop()
	}
	b.c.mu.Lock()
	ended := b.s.ended && b.s.buf.Len() == 0
	b.c.mu.Unlock()
	b.c.endStream(b.s, errors.New("h2: body closed"), !ended)
	return nil
}
