package carrier

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

var errDial = errors.New("dial tcp: i/o timeout")

func TestEdgesStayThroughOccasionalFailures(t *testing.T) {
	e := NewEdges([]string{"a:443", "b:443"})
	for i := 0; i < 200; i++ {
		var err error
		if i%20 == 0 {
			err = errDial // a lossy path: 5% of dials fail
		}
		e.Report("a:443", 80*time.Millisecond, err)
	}
	if e.Pick() != "a:443" {
		t.Fatal("a few failed dials moved the client off a working address")
	}
}

func TestEdgesFailOverAfterRepeatedFailures(t *testing.T) {
	e := NewEdges([]string{"a:443", "b:443", "c:443"})
	clk := time.Unix(1000, 0)
	e.now = func() time.Time { return clk }
	e.Report("a:443", 80*time.Millisecond, nil)
	e.Probed("b:443", 120*time.Millisecond, nil)
	e.Probed("c:443", 0, errDial)
	if e.Pick() != "a:443" {
		t.Fatal("a slower probe must not take over")
	}
	for i := 0; i < 5; i++ {
		e.Report("a:443", 0, errDial) // a burst right after a success: stay
	}
	if e.Pick() != "a:443" {
		t.Fatal("moved within seconds of a successful dial")
	}
	clk = clk.Add(11 * time.Second)
	e.Report("a:443", 0, errDial)
	if e.Pick() != "b:443" {
		t.Fatalf("failed over to %s, want the best other (b)", e.Pick())
	}
	if _, sw := e.Stats(); sw != 1 {
		t.Fatalf("switches = %d", sw)
	}
}

func TestEdgesMoveToAClearlyFasterProbe(t *testing.T) {
	e := NewEdges([]string{"a:443", "b:443"})
	for i := 0; i < 5; i++ {
		e.Report("a:443", 200*time.Millisecond, nil)
	}
	e.Probed("b:443", 180*time.Millisecond, nil)
	if e.Pick() != "a:443" {
		t.Fatal("moved for 10%")
	}
	e.Probed("b:443", 50*time.Millisecond, nil)
	e.Probed("b:443", 50*time.Millisecond, nil)
	if e.Pick() != "b:443" {
		t.Fatal("did not move to a much faster address")
	}
	list, _ := e.Stats()
	if len(list) != 2 || !list[1].InUse || list[1].Handshk <= 0 {
		t.Fatalf("stats: %+v", list)
	}
}

func TestNewEdgesEmpty(t *testing.T) {
	if NewEdges(nil) != nil {
		t.Fatal("an empty list must mean: dial the server name")
	}
	var e *Edges
	e.Report("x", 0, nil) // nil-safe
	if l, _ := e.Stats(); l != nil {
		t.Fatal("nil stats")
	}
}

func TestEdgesCountLiveBytesAndActiveSeconds(t *testing.T) {
	e := NewEdges([]string{"a:443", "b:443"})
	clk := time.Unix(5000, 0)
	e.now = func() time.Time { return clk }
	e.Moved("a:443", 1000, 200)
	e.Moved("a:443", 500, 0) // the same second: one active second
	clk = clk.Add(10 * time.Second)
	e.Moved("a:443", 0, 300)
	e.Moved("zzz:443", 9, 9) // not in the list: ignored
	e.Moved("b:443", 0, 0)   // nothing moved: not recorded
	list, _ := e.Stats()
	a, b := list[0], list[1]
	if a.BytesRx != 1500 || a.BytesTx != 500 || a.ActiveS != 2 || a.LastAt != clk.Unix() {
		t.Fatalf("a: %+v", a)
	}
	if b.BytesRx+b.BytesTx != 0 || b.ActiveS != 0 || b.LastAt != 0 {
		t.Fatalf("b: %+v", b)
	}
	var nilEdges *Edges
	nilEdges.Moved("a:443", 1, 1) // no list: harmless
}

func TestCountConnAttributesBytesToTheDialledEdge(t *testing.T) {
	e := NewEdges([]string{"a:443"})
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	cc := &countConn{Conn: c1, e: e, addr: "a:443"}
	go func() { _, _ = c2.Write([]byte("hello")); buf := make([]byte, 3); _, _ = c2.Read(buf) }()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(cc, buf); err != nil {
		t.Fatal(err)
	}
	if _, err := cc.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	list, _ := e.Stats()
	if list[0].BytesRx != 5 || list[0].BytesTx != 3 {
		t.Fatalf("%+v", list[0])
	}
}
