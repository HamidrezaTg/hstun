package cfprobe

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"hstun/internal/cfprobe/responder"
)

// overheadReserve is what a trial needs beyond its payload (handshake, headers).
const overheadReserve = 16 << 10

func (t *Tester) method(v Variant, def string) string {
	if v.Method != "" {
		return v.Method
	}
	return def
}

// finish fills the wire counters and outcome fields of a trial from the session.
func (s *sess) finish(tr *Trial, start time.Time) {
	if s.w != nil {
		tr.WireUp, tr.WireDown = s.w.up.Load(), s.w.down.Load()
	}
	tr.ALPN = s.alpn
	tr.TotalMs = time.Since(start).Milliseconds()
}

// dialFail turns a dial error into a trial outcome.
func dialFail(tr *Trial, err error) {
	o := classify(err)
	switch o {
	case "ok", "error":
		tr.Outcome = "dial_error"
	case "tls_alert", "reset", "closed", "timeout":
		tr.Outcome = "tls_error"
		tr.Err = o
	default:
		tr.Outcome = o
	}
	if tr.Err == "" {
		tr.Err = err.Error()
	}
}

// down asks the responder for n bytes on a fresh connection and reports how far
// they got.
func (t *Tester) down(ctx context.Context, v Variant, n int64) Trial {
	tr := Trial{Dir: "down", N: n, Body: -1}
	if t.budget.Remaining() < n+overheadReserve {
		tr.Outcome = "budget"
		return tr
	}
	start := time.Now()
	if v.WS {
		return t.wsTrial(ctx, v, "down", n)
	}
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		dialFail(&tr, err)
		s.finish(&tr, start)
		return tr
	}
	q := url.Values{"n": {strconv.FormatInt(n, 10)}, "id": {newID()}}
	if v.ContentType != "" {
		q.Set("ct", v.ContentType)
	}
	if v.Rate > 0 {
		q.Set("rate", strconv.Itoa(v.Rate))
		q.Set("chunk", strconv.Itoa(min(v.Rate/4+64, 16384)))
	}
	if v.Record > 0 {
		q.Set("chunk", strconv.Itoa(v.Record))
	}
	rs := reqSpec{Method: t.method(v, "GET"), URI: t.uri(v, "down", q)}
	var got int64Counter
	var resp *http.Response
	var lastAt atomicTime
	err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
		var e error
		if resp, e = s.send(ctx, rs); e != nil {
			return e
		}
		defer resp.Body.Close()
		tr.Status = resp.StatusCode
		if resp.StatusCode != 200 {
			return nil
		}
		return drainTracked(resp.Body, n, &got, &lastAt)
	})
	tr.Body = got.Load()
	if lastAt.has() {
		tr.StallMs = lastAt.get().Sub(start).Milliseconds()
	}
	s.finish(&tr, start)
	switch {
	case stalled:
		tr.Outcome = "blackhole"
	case err != nil:
		tr.Outcome = classify(err)
		tr.Err = err.Error()
	case tr.Status != 200:
		tr.Outcome = "http_" + strconv.Itoa(tr.Status)
	case got.Load() == n:
		tr.Outcome, tr.OK = "ok", true
	default:
		tr.Outcome = "closed"
	}
	return tr
}

// atomicTime is a timestamp several goroutines may set and read.
type atomicTime struct{ ns atomic.Int64 }

func (a *atomicTime) set()           { a.ns.Store(time.Now().UnixNano()) }
func (a *atomicTime) has() bool      { return a.ns.Load() != 0 }
func (a *atomicTime) get() time.Time { return time.Unix(0, a.ns.Load()) }

func drainTracked(body io.Reader, want int64, got *int64Counter, at *atomicTime) error {
	buf := make([]byte, 32<<10)
	for got.Load() < want {
		n, err := body.Read(buf)
		if n > 0 {
			got.Add(int64(n))
			at.set()
		}
		if err != nil {
			if err == io.EOF && got.Load() >= want {
				return nil
			}
			if err == io.EOF {
				return io.ErrUnexpectedEOF
			}
			return err
		}
	}
	return nil
}

// up sends n bytes on a fresh connection. What got through is what the
// responder says it received (asked again on a new connection when the answer
// was swallowed).
func (t *Tester) up(ctx context.Context, v Variant, n int64) Trial {
	tr := Trial{Dir: "up", N: n, Body: -1}
	if t.budget.Remaining() < n+overheadReserve {
		tr.Outcome = "budget"
		return tr
	}
	start := time.Now()
	if v.WS {
		return t.wsTrial(ctx, v, "up", n)
	}
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		dialFail(&tr, err)
		s.finish(&tr, start)
		return tr
	}
	id := newID()
	q := url.Values{"n": {strconv.FormatInt(n, 10)}, "id": {id}, "stall": {strconv.Itoa(int(t.cfg.Stall.Milliseconds() / 2))}}
	rs := reqSpec{Method: t.method(v, "POST"), URI: t.uri(v, "up", q), Body: n, CT: v.ContentType, Block: v.Record, Rate: v.Rate}
	var rep responder.Report
	have := false
	err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
		resp, e := s.send(ctx, rs)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		tr.Status = resp.StatusCode
		if resp.StatusCode != 200 {
			return nil
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if e != nil {
			return e
		}
		have = json.Unmarshal(b, &rep) == nil
		return nil
	})
	s.finish(&tr, start)
	if s.w != nil {
		tr.StallMs = time.Unix(0, s.w.last.Load()).Sub(start).Milliseconds() // last byte either way
	}
	if have {
		tr.Body = rep.Received
	} else {
		tr.Body = t.fetchReceived(ctx, v, id)
	}
	// the responder answered (or ended the stream) early with fewer bytes than sent
	// and nothing on our side failed: the rest went into a hole
	early := tr.Body >= 0 && tr.Body < n && (err == nil || strings.Contains(err.Error(), "NO_ERROR")) && (tr.Status == 0 || tr.Status == 200)
	switch {
	case stalled || early:
		tr.Outcome = "blackhole"
	case err != nil:
		tr.Outcome = classify(err)
		tr.Err = err.Error()
	case tr.Status != 200:
		tr.Outcome = "http_" + strconv.Itoa(tr.Status)
	case tr.Body == n:
		tr.Outcome, tr.OK = "ok", true
	default:
		tr.Outcome = "closed"
	}
	if tr.Outcome == "ok" {
		tr.StallMs = 0
	}
	return tr
}

// fetchReceived asks the responder what it saw of upload `id`, on a fresh
// baseline connection (the one that carried the upload may be dead). -1 when it
// cannot be learned.
func (t *Tester) fetchReceived(ctx context.Context, v Variant, id string) int64 {
	base := Variant{SNI: v.SNI, Host: v.Host, Edge: v.Edge, Fingerprint: v.Fingerprint, ALPN: "http/1.1"}
	for i := 0; i < 3; i++ {
		if ctx.Err() != nil || t.budget.Remaining() < overheadReserve {
			return -1
		}
		time.Sleep(t.cfg.Stall/2 + 300*time.Millisecond)
		s, err := t.dial(ctx, base)
		if err != nil {
			s.close()
			continue
		}
		rs := reqSpec{Method: "GET", URI: t.uri(base, "report", url.Values{"id": {id}})}
		var rep responder.Report
		ok := false
		_, _ = s.guard(ctx, t.cfg.Stall, func() error {
			resp, e := s.send(ctx, rs)
			if e != nil {
				return e
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return nil
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			ok = json.Unmarshal(b, &rep) == nil
			return nil
		})
		s.close()
		if ok {
			return rep.Received
		}
	}
	return -1
}

// wsTrial is down/up over a websocket upgrade.
func (t *Tester) wsTrial(ctx context.Context, v Variant, dir string, n int64) Trial {
	tr := Trial{Dir: dir, N: n, Body: -1}
	start := time.Now()
	v.ALPN = "http/1.1"
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		dialFail(&tr, err)
		s.finish(&tr, start)
		return tr
	}
	id := newID()
	q := url.Values{"id": {id}}
	if dir == "down" {
		q.Set("n", strconv.FormatInt(n, 10))
	}
	uri := t.uri(Variant{}, "ws", q)
	hdr := http.Header{}
	t.headers(hdr, s, reqSpec{Method: "GET", URI: uri})
	hdr.Set("User-Agent", s.ua)
	tp := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) { return s.c, nil }}
	var got int64Counter
	var lastAt atomicTime
	var recv int64 = -1
	err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
		c, resp, e := websocket.Dial(ctx, "https://"+s.host+uri, &websocket.DialOptions{HTTPClient: &http.Client{Transport: tp}, HTTPHeader: hdr, CompressionMode: websocket.CompressionDisabled})
		if resp != nil {
			tr.Status = resp.StatusCode
		}
		if e != nil {
			return e
		}
		defer c.CloseNow()
		c.SetReadLimit(1 << 20)
		if dir == "down" {
			for {
				typ, b, e := c.Read(ctx)
				if e != nil {
					return e
				}
				if typ == websocket.MessageText && string(b) == "done" {
					return nil
				}
				got.Add(int64(len(b)))
				lastAt.set()
			}
		}
		buf := t.payload(4096)
		for sent := int64(0); sent < n; {
			k := min(4096, n-sent)
			if e := c.Write(ctx, websocket.MessageBinary, buf[:k]); e != nil {
				return e
			}
			sent += k
			got.Add(k) // bytes handed to the socket; the responder's count is asked for below
		}
		if e := c.Write(ctx, websocket.MessageText, []byte("end")); e != nil {
			return e
		}
		_, b, e := c.Read(ctx)
		if e != nil {
			return e
		}
		if x, ok := strings.CutPrefix(string(b), "recv="); ok {
			recv, _ = strconv.ParseInt(x, 10, 64)
		}
		return nil
	})
	s.finish(&tr, start)
	if dir == "down" {
		tr.Body = got.Load()
		if lastAt.has() {
			tr.StallMs = lastAt.get().Sub(start).Milliseconds()
		}
	} else {
		tr.Body = recv
		if recv < 0 && tr.Status == 101 {
			tr.Body = t.fetchReceived(ctx, v, id)
		}
	}
	switch {
	case stalled:
		tr.Outcome = "blackhole"
	case err != nil && tr.Status != 101 && tr.Status != 0:
		tr.Outcome = "http_" + strconv.Itoa(tr.Status)
	case err != nil:
		tr.Outcome = classify(err)
		tr.Err = err.Error()
	case tr.Body == n:
		tr.Outcome, tr.OK = "ok", true
	default:
		tr.Outcome = "closed"
	}
	return tr
}
