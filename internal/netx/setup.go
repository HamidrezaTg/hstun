package netx

import (
	"net"
	"sync"
	"time"
)

// SetupWrites is how many writes of a connection SetupCoalesce looks at.
const SetupWrites = 24

// setupFlush is the size at which held bytes leave at once: a full segment.
const setupFlush = 1400 // held bytes never go beyond this: one segment

// setupConn holds the small writes a new connection makes while it sets up
// (TLS Finished, the HTTP upgrade, the tunnel's hello, the first stream opens)
// and sends the ones that arrive within hold of each other in one write.
//
// The filter on Iranian paths counts client data packets per flow and some
// destinations let only about 13 through; a session spends all of them on its
// setup, five of them as tiny writes within one millisecond. Merging them leaves
// the room to the data. Only the first n writes are looked at and nothing waits
// longer than hold, so a new connection starts at most hold later; after n writes
// every write goes straight through. The very first write (a ClientHello) is
// never held.
type setupConn struct {
	net.Conn
	hold time.Duration

	mu    sync.Mutex
	left  int // writes still looked at
	first bool
	buf   []byte
	timer *time.Timer
	err   error // a failed flush, reported to the next Write
}

// SetupCoalesce wraps c. hold <= 0 or n <= 0 returns c itself.
func SetupCoalesce(c net.Conn, hold time.Duration, n int) net.Conn {
	if hold <= 0 || n <= 0 {
		return c
	}
	return &setupConn{Conn: c, hold: hold, left: n, first: true}
}

func (s *setupConn) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	if s.left <= 0 || len(p) == 0 {
		return s.passLocked(p)
	}
	s.left--
	if s.first { // the ClientHello: the server answers it, nothing follows soon
		s.first = false
		return s.passLocked(p)
	}
	if len(s.buf) > 0 && len(s.buf)+len(p) > setupFlush { // never one write that needs a second segment for its tail
		if err := s.flushLocked(); err != nil {
			return 0, err
		}
	}
	if len(p) >= setupFlush { // a full segment of its own
		return s.passLocked(p)
	}
	s.buf = append(s.buf, p...)
	if s.left <= 0 {
		if err := s.flushLocked(); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(s.hold, s.onTimer)
	} else if len(s.buf) == len(p) {
		s.timer.Reset(s.hold) // the first held write after a flush starts the window
	}
	return len(p), nil
}

// passLocked writes p after what is held.
func (s *setupConn) passLocked(p []byte) (int, error) {
	if len(s.buf) > 0 {
		s.buf = append(s.buf, p...)
		if err := s.flushLocked(); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return s.Conn.Write(p)
}

func (s *setupConn) onTimer() {
	s.mu.Lock()
	_ = s.flushLocked()
	s.mu.Unlock()
}

func (s *setupConn) flushLocked() error {
	if s.timer != nil {
		s.timer.Stop()
	}
	if len(s.buf) == 0 {
		return nil
	}
	_, err := s.Conn.Write(s.buf)
	s.buf = s.buf[:0]
	if err != nil {
		s.err = err
	}
	return err
}

// Close sends what is held if it can do so without waiting for a blocked writer,
// then closes the connection.
func (s *setupConn) Close() error {
	if s.mu.TryLock() {
		_ = s.flushLocked()
		s.mu.Unlock()
	}
	return s.Conn.Close()
}
