package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/auth"
	"hstun/internal/proto"
	"hstun/internal/seal"
)

// Handshake version negotiation. A client tries v3 first. An exit before 0.10 does not know
// the version and answers a v3 hello as it answers anything that is not a hello (the 404 page
// on http, a close on ws), so the client then retries once with a v2 hello and remembers,
// for the rest of the process, that this exit is old (the next dial goes straight to v2).
// With min_protocol = 3 it never retries with v2.
//
// A v3 hello carries the device's clock, and an exit answers a hello outside its window the
// same way. The exit's answer has a Date header, so before a fallback to v2 the client
// compares it with its own clock: when they differ by more than clockSlack it shifts the
// timestamps of its hellos by the difference and retries v3 (a phone with a wrong clock keeps
// forward secrecy and the authenticated hello), and says so in the log.

const clockSlack = 20 * time.Second

// exitMemo is what this process learned about one exit.
type exitMemo struct {
	mu     sync.Mutex
	legacy bool          // the exit answered v2 only
	v3ok   bool          // the exit completed a v3 handshake in this process: it is never taken for a v2 exit afterwards
	skew   time.Duration // added to the local clock for hello timestamps
}

var memos sync.Map // exit address -> *exitMemo

func (c *Client) memo() *exitMemo {
	m, _ := memos.LoadOrStore(c.cfg.Client.Server+"|"+c.cfg.Client.HTTPPath+"|"+c.cfg.Client.WSPath, &exitMemo{})
	return m.(*exitMemo)
}

func (m *exitMemo) spokeV3() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.v3ok
}

func (m *exitMemo) markV3() {
	m.mu.Lock()
	m.v3ok = true
	m.mu.Unlock()
}

func (m *exitMemo) state() (legacy bool, skew time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.legacy, m.skew
}

// dateTap remembers the last Date header seen during one dial attempt.
type dateTap struct {
	clock func() time.Time
	set   atomic.Bool
	delta atomic.Int64 // server minus the unshifted local clock, nanoseconds
}

func (d *dateTap) observe(server, _ time.Time) {
	local := d.clock()
	// Date has whole-second resolution, so the true time is up to 1 s later than it says
	d.delta.Store(int64(server.Add(500 * time.Millisecond).Sub(local)))
	d.set.Store(true)
}

func (c *Client) minProtocol() int {
	if c.cfg.Client.MinProtocol >= proto.HelloV3 {
		return proto.HelloV3
	}
	return proto.HelloV2
}

// SetClockOffset makes this client's idea of the time differ from the system's by d (tests,
// and a way to reproduce a device with a wrong clock).
func (c *Client) SetClockOffset(d time.Duration) { c.clockOff.Store(int64(d)) }

func (c *Client) localNow() time.Time { return time.Now().Add(time.Duration(c.clockOff.Load())) }

// helloKey is the per-master hello key from the config (nil: none).
func (c *Client) helloKey() []byte {
	if c.cfg.Client.HelloKey == "" {
		return nil
	}
	b, err := auth.ParseHexKey(c.cfg.Client.HelloKey)
	if err != nil {
		return nil
	}
	return b
}

// oldExitAnswer reports whether err is the way an exit that does not know a v3 hello (or will
// not answer this one) ends the handshake.
func oldExitAnswer(err error) bool {
	var na *proto.NoAnswerError
	return errors.As(err, &na) && na.Clean()
}

// refuseV2Fallback is the error that ends a dial which would otherwise retry with a v2 hello, or nil when v2 may be tried. An exit that has
// already completed a v3 handshake in this process does not turn into a v2 exit: whoever sits between this device and the exit could make
// it look like one (a dropped or reset hello) to force a handshake without forward secrecy.
func refuseV2Fallback(m *exitMemo, minP int, v3err error) error {
	if m.spokeV3() {
		return fmt.Errorf("the exit spoke protocol 3 before and now does not answer a v3 hello: not falling back to protocol 2 (restart the app if the exit was really downgraded): %w", v3err)
	}
	if minP >= proto.HelloV3 {
		return fmt.Errorf("the exit did not answer a protocol 3 hello and min_protocol = 3 forbids falling back to protocol 2 (an exit older than 0.10, a wrong key, or a device clock that is off): %w", v3err)
	}
	return nil
}

// dialCarrierOnce opens one carrier session with the handshake version negotiation above.
func (c *Client) dialCarrierOnce(ctx context.Context, name string) (seal.Conn, net.Conn, int, error) {
	m := c.memo()
	legacy, skew := m.state()
	minP := c.minProtocol()
	if legacy && minP < proto.HelloV3 {
		return c.dialVersion(ctx, name, proto.HelloV2, 0, nil)
	}
	if c.cfg.Client.MaxProtocol == proto.HelloV2 {
		return c.dialVersion(ctx, name, proto.HelloV2, 0, nil)
	}
	tap := &dateTap{clock: c.localNow}
	s, raw, v, err := c.dialVersion(ctx, name, proto.HelloV3, skew, tap)
	if err == nil {
		m.markV3()
	}
	if err == nil || !oldExitAnswer(err) {
		return s, raw, v, err
	}
	v3err := err
	// A wrong clock? The Date header of the answer says what the exit thinks the time is.
	if tap.set.Load() {
		if d := time.Duration(tap.delta.Load()); d-skew > clockSlack || skew-d > clockSlack {
			c.log.Warn("this device's clock is off (measured against the exit's Date header): hellos now carry the corrected time; set the device clock to fix it",
				"off_by", (-d).Round(time.Second).String())
			m.mu.Lock()
			m.skew = d
			m.mu.Unlock()
			s, raw, v, err = c.dialVersion(ctx, name, proto.HelloV3, d, tap)
			if err == nil {
				m.markV3()
			}
			if err == nil || !oldExitAnswer(err) {
				return s, raw, v, err
			}
			v3err = err
		}
	}
	if err := refuseV2Fallback(m, minP, v3err); err != nil {
		return nil, nil, 0, err
	}
	s, raw, v, err = c.dialVersion(ctx, name, proto.HelloV2, 0, nil)
	if err != nil {
		return nil, nil, 0, v3err // v2 failed too: the first error is the better lead (most likely the key or the path)
	}
	_, skew = m.state()
	if d := time.Duration(tap.delta.Load()) - skew; !tap.set.Load() || d > clockSlack || d < -clockSlack {
		c.log.Warn("the exit does not accept protocol 3 hellos (the device clock may be off); using protocol 2, which has no forward secrecy", "server", c.cfg.Client.Server)
		return s, raw, v, nil
	}
	m.mu.Lock()
	m.legacy = true
	m.mu.Unlock()
	c.log.Info("the exit speaks protocol 2 only (older than 0.10): using it for this run; set min_protocol = 3 to refuse that", "server", c.cfg.Client.Server)
	return s, raw, v, nil
}
