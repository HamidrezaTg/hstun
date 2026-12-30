package httpmode

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"hstun/internal/auth"
	"hstun/internal/decoy"
	"hstun/internal/netx"
	"hstun/internal/proto"
)

// Hooks connect the carrier to the server's rate limiter and session handling.
type Hooks struct {
	// OnSession owns the authenticated conn until the session ends.
	OnSession func(c net.Conn, res *proto.ServerResult, ip string)
	// IP returns the real client IP of a request.
	IP func(r *http.Request) string
	// Allow and Fail implement the per-IP failed-handshake limit.
	Allow func(ip string) bool
	Fail  func(ip string)
	// Proto is the handshake (both versions, the replay cache); nil makes a default one.
	Proto *proto.Acceptor
	// Path is the secret http_path; it names the cookies that carry the request metadata.
	Path string
}

type Server struct {
	kr  *auth.Keyring
	h   Hooks
	log *slog.Logger

	names metaNames

	mu       sync.Mutex
	pending  map[string]*pendingHS
	sessions map[string]*srvSession
	gone     map[string]time.Time // ids of sessions that ended, until when they are remembered
	goneQ    []string             // the same ids, oldest first
}

// addGone remembers an ended session id for goneTTL (at most maxGone of them).
// Called with mu held.
func (s *Server) addGone(id string, now time.Time) {
	if _, ok := s.gone[id]; ok {
		return
	}
	for len(s.goneQ) >= maxGone {
		delete(s.gone, s.goneQ[0])
		s.goneQ = s.goneQ[1:]
	}
	s.gone[id] = now.Add(goneTTL)
	s.goneQ = append(s.goneQ, id)
}

// pruneGone forgets ended session ids older than goneTTL. Called with mu held.
func (s *Server) pruneGone(now time.Time) {
	for len(s.goneQ) > 0 && now.After(s.gone[s.goneQ[0]]) {
		delete(s.gone, s.goneQ[0])
		s.goneQ = s.goneQ[1:]
	}
}

type pendingHS struct {
	st   *proto.ServerState
	ip   string
	src  string // ip grouped for the per-source cap (netx.IPKey)
	wide string // the IPv6 /48 of ip, or ""
	exp  time.Time
}

// sourceKeys groups a client address for the pending-handshake caps: src is the
// address for IPv4 and the /64 for IPv6 (as the fail limiter counts), wide the
// /48 for IPv6 ("" for IPv4). An address that does not parse is its own source.
func sourceKeys(ip string) (src, wide string) {
	a := net.ParseIP(ip)
	if a == nil {
		return ip, ""
	}
	if a.To4() == nil {
		wide = a.Mask(net.CIDRMask(48, 128)).String() + "/48"
	}
	return netx.IPKey(a), wide
}

func NewServer(kr *auth.Keyring, h Hooks, log *slog.Logger) *Server {
	if h.Proto == nil {
		h.Proto = proto.NewAcceptor(kr, proto.AcceptorConfig{})
	}
	s := &Server{kr: kr, h: h, log: log, names: namesFor(h.Path), pending: map[string]*pendingHS{}, sessions: map[string]*srvSession{}, gone: map[string]time.Time{}}
	go s.reaper()
	return s
}

// Handler serves the carrier endpoints; mount it with the base path stripped.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc(pathHello, s.hello)
	m.HandleFunc(pathAuth, s.authenticate)
	m.HandleFunc(pathUp, s.up)
	m.HandleFunc(pathDown, s.down)
	m.HandleFunc(pathClose, s.close)
	m.HandleFunc("/", decoy.NotFound)
	return m
}

// readBody reads a request body with a hard cap, refusing oversize requests
// by Content-Length before reading anything. A refused body gets the decoy's 404
// like everything else that is not a valid tunnel request.
func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	if r.Method != http.MethodPost {
		decoy.NotFound(w, r)
		return nil, false
	}
	if r.ContentLength < 0 || r.ContentLength > max {
		decoy.NotFound(w, r)
		return nil, false
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(15 * time.Second))
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		decoy.NotFound(w, r)
		return nil, false
	}
	return b, true
}

func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	ip := s.h.IP(r)
	if !s.h.Allow(ip) {
		decoy.NotFound(w, r)
		return
	}
	body, ok := readBody(w, r, proto.MaxHandshakeMsg)
	if !ok {
		return
	}
	st, chal, err := s.h.Proto.Begin(body)
	if err != nil {
		// a replayed or over-quota hello came from a key holder (it verified): not a failed guess, so it does not count against the IP
		if !errors.Is(err, proto.ErrReplay) && !errors.Is(err, proto.ErrKeyBusy) {
			s.h.Fail(ip)
		}
		s.log.Warn("handshake failed", "ip", ip, "carrier", "http", "reason", err.Error())
		decoy.NotFound(w, r)
		return
	}
	cid := make([]byte, 16)
	_, _ = rand.Read(cid)
	key := hex.EncodeToString(cid)
	src, wide := sourceKeys(ip)
	s.mu.Lock()
	now := time.Now()
	perSrc := map[string]int{}
	mine, mineWide := 0, 0
	for k, p := range s.pending {
		if now.After(p.exp) {
			delete(s.pending, k)
			continue
		}
		perSrc[p.src]++
		if p.src == src {
			mine++
		}
		if wide != "" && p.wide == wide {
			mineWide++
		}
	}
	// A hello only needs a known key id (one byte, sent in clear), so without a
	// per-source cap one client could hold every pending slot and lock out the
	// real ones until the entries expire. A source is an IPv4 address or an IPv6
	// /64 (one host can rotate through a whole /64), and a /48 has a cap of its own.
	if mine >= maxPendingPerIP || (wide != "" && mineWide >= maxPendingPerWide) {
		s.mu.Unlock()
		decoy.Error(w, http.StatusTooManyRequests)
		return
	}
	if len(s.pending) >= maxPending {
		// Full: make room by dropping the oldest entry of the source that holds the
		// most, unless that is this source, so many sources together cannot keep a
		// new one out either.
		var victim string
		var vexp time.Time
		most := 0
		for _, n := range perSrc {
			most = max(most, n)
		}
		if most > mine {
			for k, p := range s.pending {
				if perSrc[p.src] == most && (victim == "" || p.exp.Before(vexp)) {
					victim, vexp = k, p.exp
				}
			}
		}
		if victim == "" {
			s.mu.Unlock()
			decoy.Error(w, http.StatusServiceUnavailable)
			return
		}
		delete(s.pending, victim)
	}
	s.pending[key] = &pendingHS{st: st, ip: ip, src: src, wide: wide, exp: now.Add(pendingTTL)}
	s.mu.Unlock()
	_, asCookie := cookieVal(r, s.names.id)
	s.names.setID(w, asCookie, key)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(chal)
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r, proto.MaxHandshakeMsg)
	if !ok {
		return
	}
	cid := s.names.readMeta(r).id
	s.mu.Lock()
	p := s.pending[cid]
	delete(s.pending, cid)
	s.mu.Unlock()
	if p == nil || time.Now().After(p.exp) {
		decoy.NotFound(w, r)
		return
	}
	res, acc, err := p.st.Finish(body)
	if err != nil {
		s.h.Fail(p.ip)
		s.log.Warn("handshake failed", "ip", p.ip, "carrier", "http", "reason", err.Error())
		decoy.NotFound(w, r)
		return
	}
	res.Carrier = proto.CarrierHTTP
	sid := make([]byte, 16)
	_, _ = rand.Read(sid)
	// A 0.9.1 client asks for capabilities on /a; an older one does not and gets the
	// answer it expects (accept and session id, 48 bytes).
	m := s.names.readMeta(r)
	caps := byte(0)
	if m.nOK {
		caps = byte(m.n) & capReq2
	}
	sess := newSrvSession(sid, res.SessionKey, p.ip, func(id string) {
		s.mu.Lock()
		delete(s.sessions, id)
		s.addGone(id, time.Now())
		s.mu.Unlock()
	})
	sess.req2 = caps&capReq2 != 0
	s.mu.Lock()
	s.sessions[sess.id] = sess
	s.mu.Unlock()
	go s.h.OnSession(sess.conn, res, p.ip)
	out := append(acc, sid...)
	if m.nOK {
		out = append(append(out, caps), capsTag(res.SessionKey, sid, caps)...)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(out)
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (*srvSession, []byte) {
	// A wrong method or a missing/malformed session id is what a scanner sends,
	// not our client, so it gets the same page as any unknown path.
	m := s.names.readMeta(r)
	sidHex := m.id
	sid, err := hex.DecodeString(sidHex)
	if r.Method != http.MethodPost || err != nil || len(sid) != 16 {
		decoy.NotFound(w, r)
		return nil, nil
	}
	s.mu.Lock()
	sess := s.sessions[sidHex]
	_, ended := s.gone[sidHex]
	s.mu.Unlock()
	if sess == nil {
		// A session id this server handed out and has since closed tells the
		// client at once (clients before 0.9.1 only end a session on 410); only
		// someone who saw the real id can get this answer. Any other id is a
		// guess and gets the same page as a missing path. A 0.9.1 client also
		// takes that 404 as the end of its session (after a restart there is no
		// record of the id).
		if ended {
			decoy.Error(w, http.StatusGone)
		} else {
			decoy.NotFound(w, r)
		}
		return nil, nil
	}
	return sess, sid
}

// authorized checks a request's tag and, in a capReq2 session, that its counter
// is new; it answers the request when not. A wrong tag is not a tunnel request
// and gets the decoy's 404; a replayed request (a valid tag seen before: only
// something that saw the real request after TLS can send one) gets 409, which a
// client takes as a failed request and retries with a new counter.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request, sess *srvSession, m reqMeta, path string, sid []byte, seq, ack uint64, body []byte) bool {
	if !sess.req2 {
		if !auth.Equal(m.tag, reqTag(sess.key, path, sid, seq, ack, body)) {
			decoy.NotFound(w, r)
			return false
		}
		return true
	}
	mx := uint64(0)
	if m.mxO {
		mx = m.mx
	}
	if !m.nOK || !auth.Equal(m.tag, reqTag2(sess.key, path, sid, seq, ack, mx, m.n, body)) {
		decoy.NotFound(w, r)
		return false
	}
	sess.mu.Lock()
	fresh := sess.replay.check(m.n)
	sess.mu.Unlock()
	if !fresh {
		decoy.Error(w, http.StatusConflict)
		return false
	}
	return true
}

func (s *Server) up(w http.ResponseWriter, r *http.Request) {
	sess, sid := s.lookup(w, r)
	if sess == nil {
		return
	}
	m := s.names.readMeta(r)
	seq, ok := m.seq, m.seqOK
	if !ok || seq == 0 {
		decoy.NotFound(w, r)
		return
	}
	body, ok := readBody(w, r, upChunk)
	if !ok {
		return
	}
	if !s.authorized(w, r, sess, m, pathUp, sid, seq, 0, body) {
		return
	}
	sess.touch()
	ack, accepted := sess.acceptUp(seq, body)
	if !accepted {
		decoy.Error(w, http.StatusTooManyRequests)
		return
	}
	if !m.cookie {
		w.Header().Set(hdrAck, strconv.FormatUint(ack, 10))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) down(w http.ResponseWriter, r *http.Request) {
	sess, sid := s.lookup(w, r)
	if sess == nil {
		return
	}
	if r.ContentLength != 0 {
		decoy.NotFound(w, r)
		return
	}
	m := s.names.readMeta(r)
	ack, ok := m.ack, m.ackOK
	if !ok {
		decoy.NotFound(w, r)
		return
	}
	if !s.authorized(w, r, sess, m, pathDown, sid, 0, ack, nil) {
		return
	}
	sess.touch()
	sess.ackDown(ack)
	// Chunk-mode clients ask for smaller responses (a path that cuts connections
	// after a few tens of KB); anything else gets the full size.
	max, holdFor, retx := downChunk, hold, rto
	if v, ok := m.mx, m.mxO; ok && v >= minDownChunk && v < downChunk {
		max, holdFor, retx = int(v), chunkHoldIdle, chunkRTO
		sess.conn.setTxLimit(chunkTxLimit)
		if sess.busy() {
			holdFor = chunkHoldBusy
		}
	}
	// The hold may outlast the server's WriteTimeout, which HTTP/2 applies to every
	// stream on its own (a reset when it expires): extend it for this answer.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(holdFor + 30*time.Second))
	deadline := time.NewTimer(holdFor)
	defer deadline.Stop()
	for {
		// Take the wake channel before looking for data, so a Write that lands
		// in between is not missed.
		wake := sess.waitDown()
		frames, closed := sess.collectDown(max, retx)
		if len(frames) > 0 {
			var buf bytes.Buffer
			for _, f := range frames {
				var h [12]byte
				binary.BigEndian.PutUint64(h[:8], f.seq)
				binary.BigEndian.PutUint32(h[8:], uint32(len(f.data)))
				buf.Write(h[:])
				buf.Write(f.data)
			}
			rc := http.NewResponseController(w)
			_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
			_, _ = w.Write(buf.Bytes())
			return
		}
		if closed {
			decoy.Error(w, http.StatusGone)
			return
		}
		select {
		case <-wake:
		case <-time.After(retx): // re-check retransmit eligibility
		case <-deadline.C:
			sess.touch()
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) close(w http.ResponseWriter, r *http.Request) {
	sess, sid := s.lookup(w, r)
	if sess == nil {
		return
	}
	if _, ok := readBody(w, r, 64); !ok {
		return
	}
	if !s.authorized(w, r, sess, s.names.readMeta(r), pathClose, sid, 0, 0, nil) {
		return
	}
	sess.conn.Close()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) reaper() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for range t.C {
		var dead []*srvSession
		s.mu.Lock()
		now := time.Now()
		for k, p := range s.pending {
			if now.After(p.exp) {
				delete(s.pending, k)
			}
		}
		s.pruneGone(now)
		for _, sess := range s.sessions {
			if sess.idleFor() > sessIdle {
				dead = append(dead, sess)
			}
		}
		s.mu.Unlock()
		for _, sess := range dead {
			s.log.Info("http session idle, closing", "ip", sess.ip)
			sess.conn.Close()
		}
	}
}

// srvSession is the server end of one HTTP-carrier session.
type srvSession struct {
	id   string
	sid  []byte
	key  []byte
	ip   string
	conn *sconn

	req2 bool // capReq2: counter-bound tags, replays refused (set before the session is published)

	mu       sync.Mutex
	replay   replayWin
	upNext   uint64
	upBuf    map[uint64][]byte
	downSeq  uint64
	unacked  []*dchunk
	lastSeen time.Time
	lastData time.Time // last time a data chunk moved in either direction
}

type dchunk struct {
	seq    uint64
	data   []byte
	sentAt time.Time
}

func newSrvSession(sid, key []byte, ip string, onGone func(string)) *srvSession {
	id := hex.EncodeToString(sid)
	s := &srvSession{id: id, sid: sid, key: key, ip: ip, upNext: 1, upBuf: map[uint64][]byte{}, lastSeen: time.Now()}
	s.conn = newSconn("hstun-http-server", ip, func() { onGone(id) })
	return s
}

// busy reports whether payload moved recently (chunk mode shortens its hold then).
func (s *srvSession) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(s.lastData) < chunkBusyFor
}

func (s *srvSession) touch() {
	s.mu.Lock()
	s.lastSeen = time.Now()
	s.mu.Unlock()
}

func (s *srvSession) idleFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(s.lastSeen)
}

// acceptUp stores an upstream chunk and delivers everything now contiguous.
// accepted=false means "too busy, retry the same chunk later".
func (s *srvSession) acceptUp(seq uint64, data []byte) (ack uint64, accepted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq < s.upNext {
		return s.upNext - 1, true // duplicate
	}
	if _, dup := s.upBuf[seq]; dup {
		return s.upNext - 1, true
	}
	if seq >= s.upNext+window {
		return 0, false
	}
	if seq == s.upNext && s.conn.rxBuffered() >= rxLimit {
		return 0, false // reader is behind; push back
	}
	s.upBuf[seq] = data
	s.lastData = time.Now()
	for {
		d, ok := s.upBuf[s.upNext]
		if !ok {
			break
		}
		delete(s.upBuf, s.upNext)
		s.upNext++
		s.conn.pushRx(d)
	}
	return s.upNext - 1, true
}

// ackDown frees downstream chunks the client has confirmed.
func (s *srvSession) ackDown(ack uint64) {
	s.mu.Lock()
	freed := 0
	i := 0
	for i < len(s.unacked) && s.unacked[i].seq <= ack {
		freed += len(s.unacked[i].data)
		i++
	}
	s.unacked = s.unacked[i:]
	s.mu.Unlock()
	if freed > 0 {
		s.conn.confirm(freed)
	}
}

// collectDown returns chunks to send on this poll: unacked chunks older than
// the retransmit timeout first, then new data. closed reports a dead session
// with nothing left to send.
func (s *srvSession) collectDown(max int, retx time.Duration) (out []*dchunk, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	budget := max
	for _, c := range s.unacked {
		if budget <= 0 {
			break
		}
		if c.sentAt.IsZero() || now.Sub(c.sentAt) >= retx {
			if len(out) > 0 && len(c.data) > budget {
				// Keep the answer within the client's budget (a client that reuses
				// connections sized it to what the connection has left); this chunk
				// goes on the next poll.
				break
			}
			c.sentAt = now
			out = append(out, c)
			budget -= len(c.data)
		}
	}
	for budget > 0 {
		d := s.conn.take(budget)
		if d == nil {
			break
		}
		s.downSeq++
		c := &dchunk{seq: s.downSeq, data: d, sentAt: now}
		s.unacked = append(s.unacked, c)
		out = append(out, c)
		budget -= len(d)
	}
	if len(out) == 0 && s.conn.isClosed() {
		return nil, true
	}
	if len(out) > 0 {
		s.lastData = now
	}
	return out, false
}

func (s *srvSession) waitDown() <-chan struct{} { return s.conn.bc.C() }
