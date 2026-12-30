package mux

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"

	"hstun/internal/seal"
)

// Shaper pads the first records of every tunnelled stream (stealth plan T12,
// like Xray's Vision): a stream that carries an inner TLS connection (a VLESS/TLS
// or HTTPS client inside the tunnel) starts with records whose sizes are the
// handshake's, ClientHello, ServerHello flight, Finished, session tickets, and
// a classifier that reads the outer record sizes can recognise TLS in TLS.
//
// It sits between yamux and the sealed conn and reads yamux's framing on the way
// out (12-byte headers: version, type, flags, stream id, length). For the first
// VPadWrites data frames of each stream it sends the frame (yamux writes its
// header and its body separately: the header is held until the body follows,
// which yamux does at once from the same goroutine) as one carrier record padded
// with seal padding frames to a size drawn as follows:
//
//   - a target T uniform in [vpadLow, vpadHigh) (1000-2400 bytes); a record
//     smaller than T is padded up to T. A ClientHello (517 bytes classic, about
//     1.9 KB with a post-quantum key share), a Finished (about 80), a session
//     ticket (250-500) and a short request all land in the same band, so their
//     sizes no longer say which is which, nor that the stream starts with a
//     handshake;
//   - a record already at or above T (a ServerHello flight with its certificate,
//     bulk data), or one whose stream has spent its band budget, gets one small
//     padding frame (19-128 bytes), so its exact length is gone at little cost;
//   - the band padding is capped at vpadBudget (4 KB) per stream and direction,
//     which covers a TLS handshake (ClientHello and Finished one way, the flight
//     and two tickets the other). The cost is at most about 10 KB per stream
//     (2 x (4 KB + 8 small frames)), about 4-6 KB for a typical TLS stream, and
//     nothing after its first 8 writes.
//
// The padding frames are seal's (pad1), which every peer that announced pad1
// drops; the shaper is still only switched on (SetActive) when the peer announced
// proto.CapVPad, so an old peer sees exactly what it saw before, and only while
// the local padding is not off.
type Shaper struct {
	seal.Conn

	active atomic.Bool

	mu      sync.Mutex
	held    []byte     // bytes waiting for the rest of an eligible frame
	pending *vpadState // the stream of the eligible frame in held
	hdr     [12]byte   // partial header
	nhdr    int        // bytes of hdr filled
	body    int        // body bytes of the current frame still to come
	streams map[uint32]*vpadState
	padded  atomic.Int64 // padding bytes sent (tests, stats)
}

type vpadState struct {
	writes int // data frames sent so far
	pad    int // padding bytes spent
}

const (
	// VPadWrites is how many data frames of each stream are shaped.
	VPadWrites = 8
	vpadLow    = 1000
	vpadHigh   = 2400
	vpadJitter = 110
	vpadBudget = 4 << 10
	// vpadMaxFrame: data frames larger than this are not held or shaped (bulk data).
	vpadMaxFrame = 8 << 10
	// vpadMaxStreams caps the tracking table (streams that never write).
	vpadMaxStreams = 4096

	yamuxHdr     = 12
	yamuxData    = 0
	flagSYN      = 1
	flagACK      = 2
	flagFIN      = 4
	flagRST      = 8
	sealOverhead = seal.FrameOverhead
)

// NewShaper wraps c; it shapes nothing until SetActive(true).
func NewShaper(c seal.Conn) *Shaper {
	return &Shaper{Conn: c, streams: map[uint32]*vpadState{}}
}

// SetActive switches shaping on or off (on: the peer announced proto.CapVPad
// and the local padding is not off).
func (s *Shaper) SetActive(on bool) { s.active.Store(on) }

// Padded is the padding the shaper has sent.
func (s *Shaper) Padded() int64 { return s.padded.Load() }

// scan walks b through the yamux framing and returns the stream state of the
// first eligible data frame that starts in b (nil if none) and whether b ends
// inside an eligible frame (its header seen, its body not complete).
func (s *Shaper) scan(b []byte) (first *vpadState, open bool) {
	var cur *vpadState
	for len(b) > 0 {
		if s.body > 0 {
			n := min(s.body, len(b))
			s.body -= n
			b = b[n:]
			if s.body == 0 {
				cur = nil
			}
			continue
		}
		n := copy(s.hdr[s.nhdr:], b)
		s.nhdr += n
		b = b[n:]
		if s.nhdr < yamuxHdr {
			break
		}
		s.nhdr = 0
		typ := s.hdr[1]
		flags := binary.BigEndian.Uint16(s.hdr[2:4])
		id := binary.BigEndian.Uint32(s.hdr[4:8])
		length := int(min(binary.BigEndian.Uint32(s.hdr[8:12]), math.MaxInt32)) // a 32-bit int would turn a big length negative
		if flags&(flagSYN|flagACK) != 0 && len(s.streams) < vpadMaxStreams {
			s.streams[id] = &vpadState{} // a stream this side opens or accepts
		}
		if typ == yamuxData {
			s.body = length
			if st := s.streams[id]; st != nil && length > 0 {
				st.writes++
				if st.writes >= VPadWrites {
					delete(s.streams, id)
				}
				if length <= vpadMaxFrame {
					cur = st
					if first == nil {
						first = st
					}
				}
			}
		}
		if flags&(flagFIN|flagRST) != 0 {
			delete(s.streams, id)
		}
	}
	return first, cur != nil && s.body > 0
}

func (s *Shaper) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	first, open := s.scan(p)
	if s.pending == nil {
		s.pending = first
	}
	buf := p
	if len(s.held) > 0 {
		s.held = append(s.held, p...)
		buf = s.held
	}
	on := s.active.Load()
	if on && open && len(buf) <= seal.MaxPlain {
		if len(s.held) == 0 {
			s.held = append([]byte(nil), p...) // the caller reuses p
		}
		return len(p), nil // the rest of the frame follows at once
	}
	st := s.pending
	s.pending = nil
	var err error
	if on && st != nil && len(buf) <= seal.MaxPlain {
		_, err = s.Conn.WriteShaped(buf, s.target(st, len(buf)+sealOverhead))
	} else {
		_, err = s.Conn.Write(buf)
	}
	s.held = s.held[:0]
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// target draws the carrier record size for a shaped record of r bytes and
// charges the padding to the stream.
func (s *Shaper) target(st *vpadState, r int) int {
	pad := min(vpadLow+rand.IntN(vpadHigh-vpadLow)-r, vpadBudget-st.pad)
	if pad > sealOverhead {
		st.pad += pad
	} else {
		pad = sealOverhead + 1 + rand.IntN(vpadJitter) // one small padding frame
	}
	s.padded.Add(int64(pad))
	return r + pad
}
