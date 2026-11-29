package entry

import (
	"sync"
	"time"

	"hstun/internal/proto"
)

// Which UDP associations count as realtime (calls, games): the entry decides when
// it opens one, from its first destination, and the same rule serves the SOCKS5
// UDP ASSOCIATE path and the device core (both open through Entry.OpenUDP).
//
//  1. Port 53 (DNS) and 443 (QUIC) are never realtime.
//  2. A first destination on a known call port is realtime: STUN/TURN 3478-3481 and
//     5349-5350 (WebRTC, WhatsApp, Teams), Google 19302-19309 (Meet, Duo), Zoom
//     8801-8810, Telegram 596-599 and 1400. A WebRTC call's socket sends its first
//     packet to a STUN or TURN server, so the call's association is caught here.
//  3. A destination learned as voice-like is realtime for the next 10 minutes: an
//     association (not 53, not 443) that within its first 5 s sends at least
//     RealtimeMinPPS datagrams in one second, every one at most RealtimeMaxBytes,
//     marks its first destination. The association that taught it stays where it
//     is: moving it to another stream would give it a new public port at the exit,
//     which breaks a running call (STUN mappings, TURN allocations). The next call
//     to the same peer or relay goes realtime from its first packet.
const (
	RealtimeMinPPS   = 20
	RealtimeMaxBytes = 400
	realtimeWatch    = 5 * time.Second
	realtimeLearnFor = 10 * time.Minute
	realtimeLearnMax = 256
)

// IsCallPort says whether port is one of the known call ports of rule 2.
func IsCallPort(port uint16) bool {
	switch {
	case port >= 3478 && port <= 3481, port == 5349, port == 5350,
		port >= 19302 && port <= 19309,
		port >= 8801 && port <= 8810,
		port >= 596 && port <= 599, port == 1400:
		return true
	}
	return false
}

// realtimeRule holds the destinations learned by rule 3.
type realtimeRule struct {
	mu      sync.Mutex
	learned map[string]time.Time // destination -> until
	now     func() time.Time
}

func newRealtimeRule() *realtimeRule {
	return &realtimeRule{learned: map[string]time.Time{}, now: time.Now}
}

// Is applies rules 1-3 to a first destination.
func (r *realtimeRule) Is(d proto.UDPDest) bool {
	if d.Port == 53 || d.Port == 443 {
		return false
	}
	if IsCallPort(d.Port) {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	until, ok := r.learned[d.String()]
	if ok && r.now().After(until) {
		delete(r.learned, d.String())
		return false
	}
	return ok
}

// learn marks d as realtime for realtimeLearnFor.
func (r *realtimeRule) learn(d proto.UDPDest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if len(r.learned) >= realtimeLearnMax {
		for k, until := range r.learned { // drop the expired ones, else any one
			if now.After(until) || len(r.learned) >= realtimeLearnMax {
				delete(r.learned, k)
			}
		}
	}
	r.learned[d.String()] = now.Add(realtimeLearnFor)
}

// Learned is the number of destinations rule 3 holds now.
func (r *realtimeRule) Learned() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.learned)
}

// watch returns the observer of one new association's sends for rule 3 (nil
// when the association cannot teach anything: DNS, QUIC, already realtime).
func (r *realtimeRule) watch(first proto.UDPDest, flags byte, onLearn func()) func(size int) {
	if first.Port == 53 || first.Port == 443 || flags&(proto.UDPFlagRealtime|proto.UDPFlagDNS) != 0 {
		return nil
	}
	w := &rtWatch{rule: r, dest: first, start: r.now(), onLearn: onLearn}
	return w.saw
}

// rtWatch counts one association's datagrams in one-second windows.
type rtWatch struct {
	rule    *realtimeRule
	dest    proto.UDPDest
	onLearn func()

	mu       sync.Mutex
	start    time.Time
	winStart time.Time
	n        int
	big      bool // a datagram over RealtimeMaxBytes in this window
	done     bool
}

func (w *rtWatch) saw(size int) {
	now := w.rule.now()
	w.mu.Lock()
	if w.done {
		w.mu.Unlock()
		return
	}
	if now.Sub(w.start) > realtimeWatch {
		w.done = true
		w.mu.Unlock()
		return
	}
	if w.winStart.IsZero() || now.Sub(w.winStart) >= time.Second {
		w.winStart, w.n, w.big = now, 0, false
	}
	w.n++
	if size > RealtimeMaxBytes {
		w.big = true
	}
	hit := !w.big && w.n >= RealtimeMinPPS
	if hit {
		w.done = true
	}
	w.mu.Unlock()
	if hit {
		w.rule.learn(w.dest)
		if w.onLearn != nil {
			w.onLearn()
		}
	}
}
