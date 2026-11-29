// Package dgram carries UDP datagrams over one tunnel stream (a KindUDP stream,
// see internal/proto/udp.go). Each direction has a small bounded queue; when it is
// full the oldest datagram is dropped and counted, so a slow stream or a slow
// reader never blocks the mux or the sender. A late voice packet is worse than a
// lost one.
package dgram

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"hstun/internal/proto"
)

// Queue defaults: 64 datagrams or 64 KB per direction, whichever is reached first.
const (
	DefaultQueueLen   = 64
	DefaultQueueBytes = 64 << 10
)

// Datagram is one UDP payload with its address (destination from the entry,
// source from the exit).
type Datagram struct {
	Addr proto.UDPDest
	Data []byte
}

// Queue is a bounded FIFO that drops the oldest entry when full. Push never blocks.
type Queue struct {
	mu       sync.Mutex
	items    []Datagram
	bytes    int
	maxN     int
	maxBytes int
	closed   bool
	ready    chan struct{} // has a token while items is not empty or the queue is closed
	drops    atomic.Int64
	onDrop   func()
}

// NewQueue makes a queue holding at most maxN datagrams and maxBytes payload bytes.
func NewQueue(maxN, maxBytes int) *Queue {
	if maxN <= 0 {
		maxN = DefaultQueueLen
	}
	if maxBytes <= 0 {
		maxBytes = DefaultQueueBytes
	}
	return &Queue{maxN: maxN, maxBytes: maxBytes, ready: make(chan struct{}, 1)}
}

func (q *Queue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Push adds d, dropping the oldest datagrams to make room. A datagram larger than
// the whole byte budget is dropped itself. It reports how many were dropped.
func (q *Queue) Push(d Datagram) int {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return 0
	}
	dropped := 0
	if len(d.Data) > q.maxBytes {
		dropped = 1
	} else {
		for len(q.items) > 0 && (len(q.items) >= q.maxN || q.bytes+len(d.Data) > q.maxBytes) {
			q.bytes -= len(q.items[0].Data)
			q.items[0] = Datagram{}
			q.items = q.items[1:]
			dropped++
		}
		q.items = append(q.items, d)
		q.bytes += len(d.Data)
	}
	q.mu.Unlock()
	if dropped > 0 {
		q.drops.Add(int64(dropped))
		if q.onDrop != nil {
			for range dropped {
				q.onDrop()
			}
		}
	}
	q.signal()
	return dropped
}

// Pop waits for a datagram. It returns false once the queue is closed and empty,
// or when stop is closed.
func (q *Queue) Pop(stop <-chan struct{}) (Datagram, bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			d := q.items[0]
			q.items[0] = Datagram{}
			q.items = q.items[1:]
			q.bytes -= len(d.Data)
			more := len(q.items) > 0
			q.mu.Unlock()
			if more {
				q.signal()
			}
			return d, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return Datagram{}, false
		}
		select {
		case <-q.ready:
		case <-stop:
			return Datagram{}, false
		}
	}
}

// Len is the number of queued datagrams.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// Drops is the number of datagrams dropped so far.
func (q *Queue) Drops() int64 { return q.drops.Load() }

// Close wakes Pop; what is still queued can be popped, nothing more is added.
func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

// Counters are shared by many associations (one set per key on the exit).
type Counters struct {
	Out   atomic.Int64 // datagrams written to the stream
	In    atomic.Int64 // datagrams read from the stream
	Drops atomic.Int64 // datagrams dropped by a full queue (either direction)
}

// Options adjust an association.
type Options struct {
	QueueLen, QueueBytes int
	// ExpectReply: the stream was opened without waiting for the exit's reply byte
	// (so the first datagram travels with the open header); read it before frames.
	ExpectReply bool
	// Counters, when set, are added to as well as the association's own.
	Counters *Counters
	// OnSend, when set, hears the payload size of every datagram given to Send.
	OnSend func(size int)
}

// ErrRefused is the association's error when the exit refused the stream.
var ErrRefused = errors.New("dgram: the exit refused the udp stream")

// Assoc is one UDP association on a stream.
type Assoc struct {
	st      net.Conn
	out, in *Queue
	done    chan struct{}
	once    sync.Once
	err     atomic.Pointer[error]
	shared  *Counters
	onSend  func(int)
	own     Counters
	last    atomic.Int64 // unix nanos of the last datagram either way
}

// New starts an association on st; Close ends it and closes st.
func New(st net.Conn, o Options) *Assoc {
	a := &Assoc{
		st:     st,
		out:    NewQueue(o.QueueLen, o.QueueBytes),
		in:     NewQueue(o.QueueLen, o.QueueBytes),
		done:   make(chan struct{}),
		shared: o.Counters,
		onSend: o.OnSend,
	}
	drop := func() {
		a.own.Drops.Add(1)
		if a.shared != nil {
			a.shared.Drops.Add(1)
		}
	}
	a.out.onDrop, a.in.onDrop = drop, drop
	a.touch()
	go a.writer()
	go a.reader(o.ExpectReply)
	return a
}

func (a *Assoc) touch() { a.last.Store(time.Now().UnixNano()) }

// Idle is how long ago the last datagram went either way.
func (a *Assoc) Idle() time.Duration { return time.Since(time.Unix(0, a.last.Load())) }

// Send queues a datagram for the stream; it never blocks.
func (a *Assoc) Send(d Datagram) {
	select {
	case <-a.done:
		return
	default:
	}
	a.touch()
	if a.onSend != nil {
		a.onSend(len(d.Data))
	}
	a.out.Push(d)
}

// Recv waits for the next datagram from the stream. It returns io.EOF (or the
// reason) once the association has ended.
func (a *Assoc) Recv() (Datagram, error) {
	d, ok := a.in.Pop(nil)
	if !ok {
		return Datagram{}, a.Err()
	}
	return d, nil
}

// Done is closed when the association ends.
func (a *Assoc) Done() <-chan struct{} { return a.done }

// Err is why the association ended (io.EOF for a clean end).
func (a *Assoc) Err() error {
	if e := a.err.Load(); e != nil {
		return *e
	}
	return io.EOF
}

// Stats returns the association's own counters.
func (a *Assoc) Stats() (out, in, drops int64) {
	return a.own.Out.Load(), a.own.In.Load(), a.own.Drops.Load()
}

// Close ends the association and its stream.
func (a *Assoc) Close() { a.fail(nil) }

func (a *Assoc) fail(err error) {
	a.once.Do(func() {
		if err != nil {
			a.err.Store(&err)
		}
		close(a.done)
		a.out.Close()
		a.in.Close()
		_ = a.st.Close()
	})
}

// writer moves the send queue to the stream, one write per frame. A slow stream
// blocks only this goroutine; Send keeps dropping the oldest meanwhile.
func (a *Assoc) writer() {
	buf := make([]byte, 0, 2048)
	for {
		d, ok := a.out.Pop(a.done)
		if !ok {
			return
		}
		fr, err := proto.AppendUDPFrame(buf[:0], d.Addr, d.Data)
		if err != nil {
			continue // not framable (too long): drop it
		}
		if _, err := a.st.Write(fr); err != nil {
			a.fail(err)
			return
		}
		if cap(fr) <= 64<<10 {
			buf = fr
		}
		a.own.Out.Add(1)
		if a.shared != nil {
			a.shared.Out.Add(1)
		}
	}
}

// reader moves frames from the stream to the receive queue. It always keeps
// reading, so the stream's window never fills behind a slow consumer.
func (a *Assoc) reader(expectReply bool) {
	if expectReply {
		code, err := proto.ReadReply(a.st)
		if err != nil {
			a.fail(err)
			return
		}
		if code != proto.ReplyOK {
			a.fail(ErrRefused)
			return
		}
	}
	buf := make([]byte, proto.MaxUDPFrame)
	for {
		d, p, err := proto.ReadUDPFrame(a.st, buf)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			a.fail(err)
			return
		}
		a.touch()
		a.own.In.Add(1)
		if a.shared != nil {
			a.shared.In.Add(1)
		}
		a.in.Push(Datagram{Addr: d, Data: append([]byte(nil), p...)})
	}
}
