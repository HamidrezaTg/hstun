package carrier

import (
	"errors"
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
