// Package h2wire parses what an HTTP/2 client sends on a connection (the
// plaintext inside TLS) into the facts a fingerprint is made of: the SETTINGS
// identifiers, values and order, the connection WINDOW_UPDATE, PRIORITY frames
// and flags, and per request the pseudo-header and header order. The capture
// tool (cmd/hellotool h2serve), the golden tests and hstun's own HTTP/2 client
// tests share it.
package h2wire

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// Preface is the client connection preface every HTTP/2 connection starts with.
const Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"

// Frame is one frame as sent, in order.
type Frame struct {
	Type     http2.FrameType
	Flags    http2.Flags
	Stream   uint32
	Settings []http2.Setting // SETTINGS (not ACK)
	Incr     uint32          // WINDOW_UPDATE
	Priority *http2.PriorityParam
	Request  *Request // HEADERS
	Len      int      // payload length
}

// Request is one request's HEADERS block.
type Request struct {
	Stream    uint32
	EndStream bool
	Fields    []hpack.HeaderField
	Block     []byte // the HPACK block as sent (HEADERS plus CONTINUATION)
	BodyLen   int    // DATA bytes seen for this stream
}

// Get is the value of the first field called name.
func (r *Request) Get(name string) string {
	for _, f := range r.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// Names is the field names in order.
func (r *Request) Names() []string {
	out := make([]string, len(r.Fields))
	for i, f := range r.Fields {
		out[i] = f.Name
	}
	return out
}

// Conn is what one connection's client side sent.
type Conn struct {
	Frames   []Frame
	Requests []*Request
}

// Parse reads a client byte stream that starts with the preface. A truncated
// last frame is ignored (a capture may end in the middle of one).
func Parse(b []byte) (*Conn, error) {
	if !bytes.HasPrefix(b, []byte(Preface)) {
		return nil, errors.New("h2wire: no client preface")
	}
	fr := http2.NewFramer(io.Discard, bytes.NewReader(b[len(Preface):]))
	dec := hpack.NewDecoder(65536, nil)
	c := &Conn{}
	streams := map[uint32]*Request{}
	var block []byte // header block being continued
	var cur *Frame
	for {
		f, err := fr.ReadFrame()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return c, nil
			}
			return c, err
		}
		h := f.Header()
		x := Frame{Type: h.Type, Flags: h.Flags, Stream: h.StreamID, Len: int(h.Length)}
		endHeaders := false
		switch f := f.(type) {
		case *http2.SettingsFrame:
			if !f.IsAck() {
				_ = f.ForeachSetting(func(s http2.Setting) error { x.Settings = append(x.Settings, s); return nil })
			}
		case *http2.WindowUpdateFrame:
			x.Incr = f.Increment
		case *http2.PriorityFrame:
			p := f.PriorityParam
			x.Priority = &p
		case *http2.HeadersFrame:
			if f.HasPriority() {
				p := f.Priority
				x.Priority = &p
			}
			x.Request = &Request{Stream: h.StreamID, EndStream: f.StreamEnded()}
			block = append([]byte(nil), f.HeaderBlockFragment()...)
			endHeaders = f.HeadersEnded()
		case *http2.ContinuationFrame:
			block = append(block, f.HeaderBlockFragment()...)
			endHeaders = f.HeadersEnded()
		case *http2.DataFrame:
			if r := streams[h.StreamID]; r != nil {
				r.BodyLen += len(f.Data())
			}
		}
		if h.Type == http2.FrameContinuation {
			if cur == nil {
				return c, errors.New("h2wire: CONTINUATION without HEADERS")
			}
		} else {
			c.Frames = append(c.Frames, x)
			if h.Type == http2.FrameHeaders {
				cur = &c.Frames[len(c.Frames)-1]
			}
		}
		if endHeaders {
			r := c.Frames[len(c.Frames)-1].Request
			if h.Type == http2.FrameContinuation {
				r = cur.Request
			}
			r.Block = block
			fields, err := dec.DecodeFull(block)
			if err != nil {
				return c, err
			}
			r.Fields = fields
			c.Requests = append(c.Requests, r)
			streams[r.Stream] = r
			block, cur = nil, nil
		}
	}
}

// Kinds of HPACK field representation (RFC 7541 section 6).
const (
	RepIndexed     = "indexed"
	RepIncremental = "literal-incremental"
	RepNotIndexed  = "literal-not-indexed"
	RepNever       = "literal-never-indexed"
	RepTableSize   = "table-size-update"
)

// Representations lists how each field of a header block is coded: the
// representation kind, and for literals whether the name is indexed and
// whether the strings use Huffman coding ("literal-incremental name=idx huff").
func Representations(block []byte) []string {
	var out []string
	i := 0
	integer := func(prefix uint) (uint64, bool) {
		if i >= len(block) {
			return 0, false
		}
		m := uint64(1)<<prefix - 1
		v := uint64(block[i]) & m
		i++
		if v < m {
			return v, true
		}
		for shift := uint(0); i < len(block); shift += 7 {
			b := block[i]
			i++
			v += uint64(b&0x7f) << shift
			if b&0x80 == 0 {
				return v, true
			}
		}
		return 0, false
	}
	str := func() (huff bool, ok bool) {
		if i >= len(block) {
			return false, false
		}
		huff = block[i]&0x80 != 0
		n, ok := integer(7)
		if !ok || i+int(n) > len(block) {
			return false, false
		}
		i += int(n)
		return huff, true
	}
	for i < len(block) {
		b := block[i]
		var kind string
		var prefix uint
		switch {
		case b&0x80 != 0:
			if _, ok := integer(7); !ok {
				return out
			}
			out = append(out, RepIndexed)
			continue
		case b&0xc0 == 0x40:
			kind, prefix = RepIncremental, 6
		case b&0xe0 == 0x20:
			if _, ok := integer(5); !ok {
				return out
			}
			out = append(out, RepTableSize)
			continue
		case b&0xf0 == 0x10:
			kind, prefix = RepNever, 4
		default:
			kind, prefix = RepNotIndexed, 4
		}
		idx, ok := integer(prefix)
		if !ok {
			return out
		}
		desc := kind
		if idx != 0 {
			desc += " name=idx"
		} else {
			h, ok := str()
			if !ok {
				return out
			}
			desc += " name=lit"
			if h {
				desc += " huff"
			}
		}
		h, ok := str()
		if !ok {
			return out
		}
		if h {
			desc += " value=huff"
		}
		out = append(out, desc)
	}
	return out
}

// Sample is one captured connection: a comment and the client bytes.
type Sample struct {
	Note string
	Raw  []byte
}

// ReadFile reads a sample file: "# " comment lines, and per connection a
// "## note" line followed by one line of hex.
func ReadFile(path string) ([]Sample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Sample
	note := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		switch {
		case l == "":
		case strings.HasPrefix(l, "## "):
			note = strings.TrimPrefix(l, "## ")
		case strings.HasPrefix(l, "#"):
		default:
			b, err := hex.DecodeString(l)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			out = append(out, Sample{Note: note, Raw: b})
			note = ""
		}
	}
	return out, sc.Err()
}

// SettingName is the RFC name of a SETTINGS identifier, or its number.
func SettingName(id http2.SettingID) string {
	switch id {
	case 0x8:
		return "ENABLE_CONNECT_PROTOCOL"
	case 0x9:
		return "NO_RFC7540_PRIORITIES"
	}
	return id.String()
}

// Describe is a readable summary of a connection: the frames before and
// including the first request, then every request's header order.
func (c *Conn) Describe() string {
	var b strings.Builder
	for _, f := range c.Frames {
		switch f.Type {
		case http2.FrameSettings:
			if f.Flags.Has(http2.FlagSettingsAck) {
				b.WriteString("SETTINGS ACK\n")
				continue
			}
			b.WriteString("SETTINGS")
			for _, s := range f.Settings {
				fmt.Fprintf(&b, " %s=%d", SettingName(s.ID), s.Val)
			}
			b.WriteString("\n")
		case http2.FrameWindowUpdate:
			fmt.Fprintf(&b, "WINDOW_UPDATE stream=%d incr=%d\n", f.Stream, f.Incr)
		case http2.FramePriority:
			fmt.Fprintf(&b, "PRIORITY stream=%d dep=%d excl=%v weight=%d\n", f.Stream, f.Priority.StreamDep, f.Priority.Exclusive, int(f.Priority.Weight)+1)
		case http2.FrameHeaders:
			fmt.Fprintf(&b, "HEADERS stream=%d end_stream=%v", f.Stream, f.Request.EndStream)
			if f.Priority != nil {
				fmt.Fprintf(&b, " priority(dep=%d excl=%v weight=%d)", f.Priority.StreamDep, f.Priority.Exclusive, int(f.Priority.Weight)+1)
			}
			b.WriteString("\n")
			for _, h := range f.Request.Fields {
				fmt.Fprintf(&b, "  %s: %s\n", h.Name, h.Value)
			}
		case http2.FrameData:
			fmt.Fprintf(&b, "DATA stream=%d len=%d end_stream=%v\n", f.Stream, f.Len, f.Flags.Has(http2.FlagDataEndStream))
		default:
			fmt.Fprintf(&b, "%s stream=%d flags=%#x len=%d\n", f.Type, f.Stream, uint8(f.Flags), f.Len)
		}
	}
	return b.String()
}
