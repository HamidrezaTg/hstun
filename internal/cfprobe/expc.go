package cfprobe

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const trickleRate = 64 // bytes per second of the lifetime trickles

// idle opens a connection, proves it works, stays quiet for d, then sends one
// more small request on the same connection.
func (t *Tester) idle(ctx context.Context, v Variant, d time.Duration) Result {
	r := Result{Exp: "C", Name: "idle", V: v, Threshold: -1, Metrics: map[string]float64{"idle_s": d.Seconds()}}
	small := func(s *sess) (Trial, error) {
		tr := Trial{Dir: "down", N: 1024}
		rs := reqSpec{Method: "GET", URI: t.uri(Variant{}, "down", url.Values{"n": {"1024"}, "id": {newID()}})}
		var got int64Counter
		var at atomicTime
		err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
			resp, e := s.send(ctx, rs)
			if e != nil {
				return e
			}
			defer resp.Body.Close()
			tr.Status = resp.StatusCode
			return drainTracked(resp.Body, 1024, &got, &at)
		})
		tr.Body = got.Load()
		if stalled {
			return tr, fmt.Errorf("blackhole")
		}
		return tr, err
	}
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		r.Outcome = "dial_error"
		r.Notes = append(r.Notes, err.Error())
		return r
	}
	r.ALPN = s.alpn
	if _, err := small(s); err != nil {
		r.Outcome = "first_request_failed"
		r.Notes = append(r.Notes, err.Error())
		return r
	}
	select {
	case <-time.After(d):
	case <-ctx.Done():
		r.Outcome = "aborted"
		return r
	}
	_, err = small(s)
	switch {
	case err == nil:
		r.Outcome = "ok"
	case err.Error() == "blackhole":
		r.Cut, r.Outcome, r.Mode = true, "blackhole", "blackhole"
	default:
		r.Cut, r.Outcome, r.Mode = true, classify(err), classify(err)
	}
	if d >= 100*time.Second && r.Cut {
		r.Notes = append(r.Notes, "an idle this long may also be the origin's own 120 s idle timeout")
	}
	return r
}

// lifetime trickles trickleRate bytes/s down one connection for up to `life`,
// optionally after pre bytes have already moved on it, and notes when data
// stops.
func (t *Tester) lifetime(ctx context.Context, v Variant, life time.Duration, pre int64) Result {
	r := Result{Exp: "C", Name: "lifetime", Dir: "down", V: v, Threshold: -1, Metrics: map[string]float64{"life_s": life.Seconds(), "pre_bytes": float64(pre)}}
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		r.Outcome = "dial_error"
		r.Notes = append(r.Notes, err.Error())
		return r
	}
	r.ALPN = s.alpn
	stall := max(t.cfg.Stall, 8*time.Second) // a trickle has quiet seconds of its own
	if pre > 0 {
		rs := reqSpec{Method: "GET", URI: t.uri(Variant{}, "down", url.Values{"n": {strconv.FormatInt(pre, 10)}, "id": {newID()}})}
		var got int64Counter
		var at atomicTime
		err, stalled := s.guard(ctx, t.cfg.Stall, func() error {
			resp, e := s.send(ctx, rs)
			if e != nil {
				return e
			}
			defer resp.Body.Close()
			return drainTracked(resp.Body, pre, &got, &at)
		})
		if err != nil || stalled {
			r.Outcome = "pre_transfer_failed"
			r.Cut = true
			r.Notes = append(r.Notes, fmt.Sprintf("the %d-byte warm-up transfer was cut after %d bytes", pre, got.Load()))
			return r
		}
	}
	want := int64(life.Seconds()) * trickleRate
	rs := reqSpec{Method: "GET", URI: t.uri(Variant{}, "down", url.Values{"n": {strconv.FormatInt(want, 10)}, "rate": {strconv.Itoa(trickleRate)}, "chunk": {"64"}, "id": {newID()}})}
	var got int64Counter
	var at atomicTime
	start := time.Now()
	lctx, cancel := context.WithTimeout(ctx, life+20*time.Second)
	defer cancel()
	err, stalled := s.guard(lctx, stall, func() error {
		resp, e := s.send(lctx, rs)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		return drainTracked(resp.Body, want, &got, &at)
	})
	alive := time.Since(start)
	if at.has() {
		alive = at.get().Sub(start)
	}
	r.Metrics["alive_s"] = alive.Seconds()
	r.Metrics["bytes"] = float64(got.Load())
	switch {
	case err == nil && !stalled && got.Load() >= want:
		r.Outcome = "ok"
	case stalled:
		r.Cut, r.Outcome, r.Mode = true, "blackhole", "blackhole"
	default:
		r.Cut, r.Outcome, r.Mode = true, classify(err), classify(err)
	}
	r.StallMs = alive.Milliseconds()
	return r
}

// lifeEcho keeps a full-duplex echo going (one small message a second) for up
// to life: both directions are active, which is what a tunnel looks like.
func (t *Tester) lifeEcho(ctx context.Context, v Variant, life time.Duration) Result {
	r := Result{Exp: "C", Name: "lifetime_echo", Dir: "both", V: v, Threshold: -1, Metrics: map[string]float64{"life_s": life.Seconds()}}
	v.ALPN = "http/1.1"
	s, err := t.dial(ctx, v)
	defer s.close()
	if err != nil {
		r.Outcome = "dial_error"
		r.Notes = append(r.Notes, err.Error())
		return r
	}
	uri := t.uri(Variant{}, "echo", url.Values{"id": {newID()}, "stall": {"20000"}})
	hdr := http.Header{}
	rs := reqSpec{Method: "POST", URI: uri}
	t.headers(hdr, s, rs)
	hdr.Set("Transfer-Encoding", "chunked")
	var head []byte
	head = fmt.Appendf(head, "POST %s HTTP/1.1\r\nHost: %s\r\n", uri, s.host)
	var hb headBuf
	_ = hdr.Write(&hb)
	head = append(append(head, hb...), "\r\n"...)
	var echoed int64Counter
	var at atomicTime
	var sent int64
	start := time.Now()
	stall := max(t.cfg.Stall, 8*time.Second)
	lctx, cancel := context.WithTimeout(ctx, life+20*time.Second)
	defer cancel()
	err, stalled := s.guard(lctx, stall, func() error {
		if _, e := s.c.Write(head); e != nil {
			return e
		}
		errc := make(chan error, 1)
		go func() {
			resp, e := http.ReadResponse(bufio.NewReader(s.c), &http.Request{Method: "POST"})
			if e != nil {
				errc <- e
				return
			}
			buf := make([]byte, 4096)
			for {
				n, e := resp.Body.Read(buf)
				if n > 0 {
					echoed.Add(int64(n))
					at.set()
				}
				if e != nil {
					errc <- e
					return
				}
			}
		}()
		msg := make([]byte, 64)
		copy(msg, t.blob)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for time.Since(start) < life {
			select {
			case e := <-errc:
				return e
			case <-lctx.Done():
				return lctx.Err()
			case <-tick.C:
			}
			if echoed.Load() > 0 && time.Since(at.get()) > max(t.cfg.Stall, 3*time.Second) {
				return errEchoStopped
			}
			if _, e := fmt.Fprintf(s.c, "%x\r\n", len(msg)); e != nil {
				return e
			}
			if _, e := s.c.Write(append(append([]byte{}, msg...), '\r', '\n')); e != nil {
				return e
			}
			sent += int64(len(msg))
		}
		_, _ = io.WriteString(s.c, "0\r\n\r\n")
		return nil
	})
	alive := time.Since(start)
	if at.has() {
		alive = at.get().Sub(start)
	}
	r.Metrics["alive_s"], r.Metrics["sent"], r.Metrics["echoed"] = alive.Seconds(), float64(sent), float64(echoed.Load())
	switch {
	case echoed.Load() == 0 && !stalled && err == nil:
		r.Outcome = "echo_unsupported"
		r.Notes = append(r.Notes, "no echo came back at all: a front that buffers request bodies cannot run this test")
	case echoed.Load() == 0:
		r.Outcome = "echo_unsupported"
		r.Notes = append(r.Notes, "no echo came back at all : a front that buffers request bodies cannot run this test")
	case err == nil && !stalled:
		r.Outcome = "ok"
	case stalled || errors.Is(err, errEchoStopped):
		r.Cut, r.Outcome, r.Mode = true, "blackhole", "blackhole"
	default:
		r.Cut, r.Outcome, r.Mode = true, classify(err), classify(err)
	}
	return r
}

var errEchoStopped = errors.New("echo stopped while we kept sending")

type headBuf []byte

func (h *headBuf) Write(p []byte) (int, error) { *h = append(*h, p...); return len(p), nil }

// ExpC runs the time-based measurements in parallel (idle gaps, lifetime
// trickles with and without earlier traffic, a full-duplex echo).
func (t *Tester) ExpC(ctx context.Context) []Result {
	c := &t.cfg
	var mu sync.Mutex
	var out []Result
	var wg sync.WaitGroup
	add := func(r Result) {
		mu.Lock()
		out = append(out, r)
		mu.Unlock()
		c.Log("C %s idle/life=%v alive=%.0fs: cut=%v outcome=%s", r.Name, r.Metrics["idle_s"], r.Metrics["alive_s"], r.Cut, r.Outcome)
	}
	run := func(f func() Result) {
		wg.Add(1)
		go func() { defer wg.Done(); add(f()) }()
	}
	base := Variant{Factor: "base", ALPN: "http/1.1"}
	for _, d := range c.Idles {
		d := d
		for _, alpn := range []string{"http/1.1", "h2"} {
			v := base
			v.ALPN = alpn
			run(func() Result { return t.idle(ctx, v, d) })
		}
	}
	for _, pre := range []int64{0, 16 << 10} {
		pre := pre
		run(func() Result { return t.lifetime(ctx, base, c.Life, pre) })
	}
	run(func() Result { return t.lifeEcho(ctx, base, c.Life) })
	wg.Wait()
	// drop the h2 rows that fell back to http/1.1: they repeat the other row
	var res []Result
	for _, r := range out {
		if r.V.ALPN == "h2" && r.ALPN != "h2" {
			continue
		}
		res = append(res, r)
	}
	return res
}
