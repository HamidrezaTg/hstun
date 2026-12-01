// Package entry is the side of the tunnel that owns the user-facing listeners
// (named forwards and SOCKS5) and opens a multiplexed stream per connection.
// It works the same whether it dialed the carrier or accepted it.
package entry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"hstun/internal/auth"
	"hstun/internal/mux"
	"hstun/internal/proto"
)

var (
	ErrNoSession = errors.New("no tunnel session available")
	ErrKeyCap    = errors.New("too many sessions for this key")
	ErrNoUDP     = errors.New("no tunnel session whose exit carries udp")
)

// Session is one authenticated carrier session registered with the hub.
type Session struct {
	id    uint64
	Name  string
	KeyID byte
	// LimitKey is what the per-key session cap counts by (user id or key id); empty = the key id.
	LimitKey string
	// User is the per-user token of the session (nil for a static key).
	User    *auth.UserToken
	Carrier byte
	IP      string
	Since   time.Time
	Mux     *yamux.Session
	// Padding reports whether the peer announced that it reads padding frames (nil = unknown).
	Padding func() bool
	// UDP is what the peer (an exit) announced about KindUDP streams: proto.UDPNone,
	// UDPDNS or UDPAll (nil = none). No UDP stream goes to a session below the level it needs.
	UDP func() int
	// Draining sessions take no new streams; the ones they have run to the end.
	Draining atomic.Bool
	// Realtime sessions carry only realtime UDP associations (calls): the entry
	// opened them for that (it announces proto.CapRealtime), and no other stream goes
	// to them. On an exit the flag records that the entry announced it.
	Realtime atomic.Bool
	// Proto is the handshake version the session was set up with (2 or 3).
	Proto int
}

// Hub tracks live tunnel sessions and opens streams on the least loaded one.
type Hub struct {
	mu           sync.Mutex
	next         uint64
	sessions     map[uint64]*Session
	perKey       map[string]int
	maxPerKey    int
	maxStreams   int
	openTimeout  time.Duration
	replyTimeout time.Duration
	// ensureRT, when set, makes sure a realtime session is up (or gives up) before a
	// realtime association is opened; it returns at once when it cannot have one.
	ensureRT func(ctx context.Context)
}

// SetRealtime sets what OpenUDP calls before it opens a realtime association
// (the client dials its realtime session there). Call it before serving.
func (h *Hub) SetRealtime(ensure func(ctx context.Context)) { h.ensureRT = ensure }

// NewHub creates a hub; maxPerKey 0 means no per-key session cap.
func NewHub(maxPerKey, maxStreams int) *Hub {
	return &Hub{
		sessions:     map[uint64]*Session{},
		perKey:       map[string]int{},
		maxPerKey:    maxPerKey,
		maxStreams:   maxStreams,
		openTimeout:  10 * time.Second,
		replyTimeout: 10 * time.Second,
	}
}

// Add registers a session, enforcing the per-key cap.
func (h *Hub) Add(s *Session) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.LimitKey == "" {
		s.LimitKey = fmt.Sprintf("k%02x", s.KeyID)
	}
	if h.maxPerKey > 0 && h.perKey[s.LimitKey] >= h.maxPerKey {
		return ErrKeyCap
	}
	h.next++
	s.id = h.next
	h.sessions[s.id] = s
	h.perKey[s.LimitKey]++
	return nil
}

// CloseWhere closes every session for which drop returns true and says how many.
func (h *Hub) CloseWhere(drop func(*Session) bool) int {
	h.mu.Lock()
	var hit []*Session
	for _, s := range h.sessions {
		if drop(s) {
			hit = append(hit, s)
		}
	}
	h.mu.Unlock()
	for _, s := range hit {
		_ = s.Mux.Close()
	}
	return len(hit)
}

// Remove unregisters a session.
func (h *Hub) Remove(s *Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.sessions[s.id]; ok {
		delete(h.sessions, s.id)
		h.perKey[s.LimitKey]--
	}
}

// Count is the number of live sessions.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
}

// SessionInfo is the /stats view of a session.
type SessionInfo struct {
	ID      uint64    `json:"id"`
	Name    string    `json:"name"`
	Carrier string    `json:"carrier"`
	IP      string    `json:"ip"`
	Since   time.Time `json:"since"`
	Streams int       `json:"streams"`
	Padding bool      `json:"padding"`
	User    string    `json:"user,omitempty"`
	// Realtime: a session only for realtime UDP associations (calls).
	Realtime bool `json:"realtime,omitempty"`
	// Proto is the handshake version (2 or 3).
	Proto int `json:"proto,omitempty"`
}

// Snapshot lists live sessions.
func (h *Hub) Snapshot() []SessionInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]SessionInfo, 0, len(h.sessions))
	for _, s := range h.sessions {
		c := "ws"
		if s.Carrier == proto.CarrierHTTP {
			c = "http"
		}
		u := ""
		if s.User != nil {
			u = s.User.IDHex()
		}
		out = append(out, SessionInfo{s.id, s.Name, c, s.IP, s.Since, s.Mux.NumStreams(), s.Padding != nil && s.Padding(), u, s.Realtime.Load(), s.Proto})
	}
	return out
}

// ActiveStreams is the number of streams open on all live sessions.
func (h *Hub) ActiveStreams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, s := range h.sessions {
		n += s.Mux.NumStreams()
	}
	return n
}

// CloseAll closes every live session (the streams on them end as resets).
func (h *Hub) CloseAll() {
	h.mu.Lock()
	all := make([]*Session, 0, len(h.sessions))
	for _, s := range h.sessions {
		all = append(all, s)
	}
	h.mu.Unlock()
	for _, s := range all {
		_ = s.Mux.Close()
	}
}

// candidates returns the live sessions for ordinary streams (not realtime ones),
// under the stream cap, least loaded first.
func (h *Hub) candidates() []*Session { return h.pick(false) }

// pick returns live sessions of one kind (realtime or not) under the stream cap,
// least loaded first. A
// session that is being replaced (Draining) is used only when nothing else is
// there: between the old session being flagged and the new one coming up there
// can be a moment with no other session, and a stream then is better served
// by the old one than refused.
func (h *Hub) pick(realtime bool) []*Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out, drain []*Session
	for _, s := range h.sessions {
		if s.Realtime.Load() != realtime || s.Mux.IsClosed() || s.Mux.NumStreams() >= h.maxStreams {
			continue
		}
		if s.Draining.Load() {
			drain = append(drain, s)
		} else {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		out = drain
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Mux.NumStreams() < out[j-1].Mux.NumStreams(); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// OpenStream opens a stream on the least loaded session, sends the open
// header and waits for the client's one-byte reply. The returned code is the
// client's reply (0 = connected); err is non-nil if no stream could be set up.
func (h *Hub) OpenStream(ctx context.Context, hdr proto.OpenHeader) (net.Conn, byte, error) {
	cands := h.candidates()
	if len(cands) == 0 {
		return nil, proto.ReplyFailure, ErrNoSession
	}
	var lastErr error
	for _, s := range cands {
		if err := ctx.Err(); err != nil {
			return nil, proto.ReplyFailure, err
		}
		st, err := s.Mux.OpenStream()
		if err != nil {
			lastErr = err
			continue
		}
		_ = st.SetDeadline(time.Now().Add(h.replyTimeout))
		if err := proto.WriteOpen(st, hdr); err != nil {
			_ = st.Close()
			lastErr = err
			continue
		}
		code, err := proto.ReadReply(st)
		if err != nil {
			_ = st.Close()
			lastErr = err
			continue
		}
		_ = st.SetDeadline(time.Time{})
		if code != proto.ReplyOK {
			_ = st.Close()
			return nil, code, nil
		}
		return mux.Stream{Stream: st}, proto.ReplyOK, nil
	}
	return nil, proto.ReplyFailure, lastErr
}

// UDPLevel is the best KindUDP support among the live sessions (proto.UDPNone,
// UDPDNS or UDPAll): what the exit announced. Until a session has heard the
// announcement it counts as none.
func (h *Hub) UDPLevel() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	best := proto.UDPNone
	for _, s := range h.sessions {
		if s.UDP != nil && !s.Mux.IsClosed() && !s.Draining.Load() && !s.Realtime.Load() {
			best = max(best, s.UDP())
		}
	}
	return best
}

// RealtimeCount is the number of live realtime sessions.
func (h *Hub) RealtimeCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, s := range h.sessions {
		if s.Realtime.Load() {
			n++
		}
	}
	return n
}

// OpenUDP opens a KindUDP stream on the least loaded session whose exit announced
// at least level need. A realtime association goes to a realtime session when
// there is one (SetRealtime gets a chance to bring one up first) and to an
// ordinary session otherwise. It does not wait for the exit's reply byte: the
// first datagram goes right behind the open header (one round trip for a DNS
// query), and the caller reads the reply first (dgram.Options.ExpectReply).
// onRT says whether the stream went to a realtime session.
func (h *Hub) OpenUDP(ctx context.Context, payload string, need int, realtime bool) (st net.Conn, onRT bool, err error) {
	cands := h.candidates()
	if realtime {
		if h.ensureRT != nil {
			h.ensureRT(ctx)
		}
		cands = append(h.pick(true), cands...)
	}
	var lastErr error = ErrNoUDP
	for _, s := range cands {
		if s.UDP == nil || s.UDP() < need {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		ys, err := s.Mux.OpenStream()
		if err != nil {
			lastErr = err
			continue
		}
		_ = ys.SetWriteDeadline(time.Now().Add(h.replyTimeout))
		if err := proto.WriteOpen(ys, proto.OpenHeader{Kind: proto.KindUDP, Payload: payload}); err != nil {
			_ = ys.Close()
			lastErr = err
			continue
		}
		_ = ys.SetWriteDeadline(time.Time{})
		return mux.Stream{Stream: ys}, s.Realtime.Load(), nil
	}
	return nil, false, lastErr
}
