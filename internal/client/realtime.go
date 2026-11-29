package client

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/entry"
	"hstun/internal/mux"
	"hstun/internal/proto"
)

// The realtime session (entry role): a carrier session of its own for realtime UDP
// associations (calls), so a download on the main sessions cannot queue voice
// packets behind it. It is dialed when the first realtime association opens, on
// the carrier the client uses now, never on chunk (a new TLS connection per
// request is no place for a call; realtime associations then stay on the main
// sessions). Its writes go through a mux.Coalescer (mux.CoalesceWindow), it
// announces proto.CapRealtime so a new exit coalesces too, it keeps the normal
// keepalive and padding, and it closes once it has carried no stream for
// rtTiming.idle (2 min). To the exit it is just one more session of the same key.

// rtTimes are the realtime session's timings (SetRealtimeTiming changes them in tests).
type rtTimes struct {
	idle  time.Duration // no association on it for this long: close
	tick  time.Duration // how often idleness is checked
	wait  time.Duration // how long an association waits for the session to come up
	retry time.Duration // after a failed attempt, realtime stays on the main sessions this long
}

var (
	rtMu     sync.Mutex
	rtTiming = rtTimes{idle: 2 * time.Minute, tick: 5 * time.Second, wait: 2 * time.Second, retry: 30 * time.Second}
)

func realtimeTimes() rtTimes {
	rtMu.Lock()
	defer rtMu.Unlock()
	return rtTiming
}

// SetRealtimeTiming sets the realtime session's idle close, check period, wait for
// it to come up and retry pause (tests); it returns a function that restores them.
func SetRealtimeTiming(idle, tick, wait, retry time.Duration) (restore func()) {
	rtMu.Lock()
	defer rtMu.Unlock()
	old := rtTiming
	rtTiming = rtTimes{idle, tick, wait, retry}
	return func() { rtMu.Lock(); rtTiming = old; rtMu.Unlock() }
}

// rtState is the realtime session's lifecycle.
type rtState struct {
	mu        sync.Mutex
	up        chan struct{} // closed when the session is usable; nil when none is running or dialing
	failUntil time.Time
}

// ensureRealtime brings the realtime session up if it can (or waits for the one
// being dialed), at most rtTiming.wait (2 s). It returns at once when realtime sessions
// are off, the client is not running, or the carrier is chunk.
func (c *Client) ensureRealtime(ctx context.Context) {
	if c.cfg.Client.RealtimeSession == "off" {
		return
	}
	run := c.runCtx.Load()
	if run == nil || run.soft.Err() != nil {
		return
	}
	name, _ := c.pick.current()
	if name == "chunk" {
		return
	}
	c.rt.mu.Lock()
	up := c.rt.up
	if up == nil {
		if time.Now().Before(c.rt.failUntil) {
			c.rt.mu.Unlock()
			return
		}
		up = make(chan struct{})
		c.rt.up = up
		go c.runRealtime(run.hard, name, up)
	}
	c.rt.mu.Unlock()
	t := time.NewTimer(realtimeTimes().wait)
	defer t.Stop()
	select {
	case <-up:
	case <-t.C:
	case <-ctx.Done():
	}
}

// runCtx are the contexts of a running client: soft ends with a stop request,
// hard when the sessions are torn down.
type runCtx struct{ soft, hard context.Context }

// runRealtime dials and runs one realtime session; up is closed once the exit's
// announcement arrived (the hub can use it) or the attempt is over. A session
// that never heard the announcement (dial failed, the exit refused it, for
// instance over max_sessions_per_key) keeps realtime on the main sessions for
// rtTiming.retry (30 s).
func (c *Client) runRealtime(ctx context.Context, name string, up chan struct{}) {
	var once sync.Once
	var heard atomic.Bool
	defer func() {
		c.rt.mu.Lock()
		c.rt.up = nil
		if !heard.Load() {
			c.rt.failUntil = time.Now().Add(realtimeTimes().retry)
		}
		c.rt.mu.Unlock()
		once.Do(func() { close(up) })
	}()
	sealed, err := c.dialCarrier(ctx, name)
	if err != nil {
		c.log.Warn("realtime session: dial failed; realtime associations stay on the main sessions", "carrier", name, "err", err, "retry_in", realtimeTimes().retry)
		return
	}
	defer sealed.Close()
	// Go's net package sets TCP_NODELAY on every TCP connection already, so each
	// coalesced record leaves at once.
	co := mux.NewCoalescer(sealed, mux.CoalesceWindow)
	var mopts []mux.Option
	if carrierID(name) == proto.CarrierHTTP {
		mopts = append(mopts, mux.SlowCarrier())
	}
	ms, err := mux.Dialer(co, c.ping, mopts...)
	if err != nil {
		return
	}
	defer ms.Close()
	var level atomic.Int32
	onCaps := func(p string) {
		if proto.HasCap(p, proto.CapPadding) {
			sealed.SetPeerPadding(true)
		}
		level.Store(int32(proto.UDPLevel(p)))
		heard.Store(true)
		once.Do(func() { close(up) })
	}
	mux.AnnounceCaps(ms, proto.CapPadding+" "+proto.CapRealtime)
	sess := &entry.Session{
		Name: c.cfg.Client.Name, Carrier: carrierID(name),
		IP: c.cfg.Client.Server, Since: time.Now(), Mux: ms,
		UDP: func() int { return int(level.Load()) },
	}
	sess.Realtime.Store(true)
	if err := c.hub.Add(sess); err != nil {
		return
	}
	defer c.hub.Remove(sess)
	go mux.Refuse(ms, onCaps)
	c.log.Info("realtime session up", "carrier", name)
	tm := realtimeTimes()
	tick := time.NewTicker(tm.tick)
	defer tick.Stop()
	quiet := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ms.CloseChan():
			c.log.Info("realtime session ended", "carrier", name)
			return
		case <-tick.C:
		}
		if ms.NumStreams() > 0 {
			quiet = time.Now()
			continue
		}
		if time.Since(quiet) >= tm.idle {
			c.log.Info("realtime session closed: no realtime association for a while", "idle", tm.idle.String())
			return
		}
	}
}

// RealtimeSessions is the number of realtime sessions up (0 or 1).
func (c *Client) RealtimeSessions() int {
	if c.hub == nil {
		return 0
	}
	return c.hub.RealtimeCount()
}
