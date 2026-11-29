package dgram

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"hstun/internal/proto"
)

var dst = proto.UDPDest{IP: netip.MustParseAddr("192.0.2.1"), Port: 9}

func dg(i int) Datagram { return Datagram{Addr: dst, Data: []byte(fmt.Sprintf("d%03d", i))} }

func TestQueueDropsTheOldest(t *testing.T) {
	q := NewQueue(4, 1<<20)
	for i := range 10 {
		q.Push(dg(i))
	}
	if q.Len() != 4 || q.Drops() != 6 {
		t.Fatalf("len %d drops %d", q.Len(), q.Drops())
	}
	for i := 6; i < 10; i++ {
		d, ok := q.Pop(nil)
		if !ok || string(d.Data) != fmt.Sprintf("d%03d", i) {
			t.Fatalf("popped %q, want d%03d (the newest four)", d.Data, i)
		}
	}
	// the byte budget counts too
	q = NewQueue(100, 10)
	q.Push(Datagram{Data: make([]byte, 6)})
	q.Push(Datagram{Data: make([]byte, 6)}) // pushes the first out
	if q.Len() != 1 || q.Drops() != 1 {
		t.Fatalf("bytes: len %d drops %d", q.Len(), q.Drops())
	}
	q.Push(Datagram{Data: make([]byte, 11)}) // larger than the budget: dropped itself
	if q.Len() != 1 || q.Drops() != 2 {
		t.Fatalf("oversized: len %d drops %d", q.Len(), q.Drops())
	}
	q.Close()
	if _, ok := q.Pop(nil); !ok {
		t.Fatal("a closed queue lost what it held")
	}
	if _, ok := q.Pop(nil); ok {
		t.Fatal("a closed empty queue popped")
	}
}

func TestQueuePopStops(t *testing.T) {
	q := NewQueue(0, 0)
	stop := make(chan struct{})
	go func() { time.Sleep(50 * time.Millisecond); close(stop) }()
	if _, ok := q.Pop(stop); ok {
		t.Fatal("popped from an empty queue")
	}
}

// echoEnd reads frames from c and writes them back.
func echoEnd(c net.Conn) {
	buf := make([]byte, proto.MaxUDPFrame)
	for {
		d, p, err := proto.ReadUDPFrame(c, buf)
		if err != nil {
			c.Close()
			return
		}
		fr, _ := proto.AppendUDPFrame(nil, d, p)
		if _, err := c.Write(fr); err != nil {
			return
		}
	}
}

func TestAssocEcho(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		_ = proto.WriteReply(b, proto.ReplyOK)
		echoEnd(b)
	}()
	var shared Counters
	as := New(a, Options{ExpectReply: true, Counters: &shared})
	defer as.Close()
	for i := range 20 {
		as.Send(dg(i))
		d, err := as.Recv()
		if err != nil || d.Addr != dst || string(d.Data) != fmt.Sprintf("d%03d", i) {
			t.Fatalf("%d: %v %q %v", i, d.Addr, d.Data, err)
		}
	}
	// the writer counts a datagram after its Write returns, which can be after the echo came back
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if out, _, _ := as.Stats(); out == 20 && shared.Out.Load() == 20 {
			break
		}
	}
	if out, in, _ := as.Stats(); out != 20 || in != 20 || shared.Out.Load() != 20 || shared.In.Load() != 20 {
		t.Fatalf("counters %d %d %d %d", out, in, shared.Out.Load(), shared.In.Load())
	}
}

// A stream that does not move (nobody reads the other end) must not block Send;
// the oldest datagrams are dropped instead.
func TestAssocNeverBlocksOnAStuckStream(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	as := New(a, Options{QueueLen: 8})
	defer as.Close()
	start := time.Now()
	for i := range 1000 {
		as.Send(Datagram{Addr: dst, Data: bytes.Repeat([]byte{byte(i)}, 100)})
	}
	if time.Since(start) > time.Second {
		t.Fatal("Send blocked on a stuck stream")
	}
	if _, _, drops := as.Stats(); drops < 1000-8-1 {
		t.Fatalf("drops %d", drops)
	}
}

// A consumer that does not read must not stall the stream: the reader keeps
// draining it and the receive queue drops the oldest.
func TestAssocSlowReaderDropsTheOldest(t *testing.T) {
	a, b := net.Pipe()
	as := New(a, Options{QueueLen: 4})
	defer as.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			fr, _ := proto.AppendUDPFrame(nil, dst, []byte(fmt.Sprintf("d%03d", i)))
			_ = b.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if _, err := b.Write(fr); err != nil {
				t.Errorf("the stream stalled at frame %d: %v", i, err)
				return
			}
		}
	}()
	<-done
	time.Sleep(50 * time.Millisecond)
	d, err := as.Recv()
	if err != nil || string(d.Data) != "d046" {
		t.Fatalf("first kept datagram %q %v, want d046", d.Data, err)
	}
	if _, _, drops := as.Stats(); drops != 46 {
		t.Fatalf("drops %d, want 46", drops)
	}
	b.Close()
	for {
		if _, err := as.Recv(); err != nil {
			if err != io.EOF {
				t.Fatalf("end: %v", err)
			}
			break
		}
	}
}

func TestAssocRefused(t *testing.T) {
	a, b := net.Pipe()
	go func() { _ = proto.WriteReply(b, proto.ReplyNotAllowed); b.Close() }()
	as := New(a, Options{ExpectReply: true})
	select {
	case <-as.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("a refused association stayed up")
	}
	if _, err := as.Recv(); err != ErrRefused {
		t.Fatalf("err %v", err)
	}
}
