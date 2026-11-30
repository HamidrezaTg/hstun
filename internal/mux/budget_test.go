package mux

import (
	"testing"

	"github.com/hashicorp/yamux"
)

func TestBudgetAccounts(t *testing.T) {
	b := NewBudget(10, 6)
	reset := make(chan *yamux.Stream, 4)
	b.reset = func(s *yamux.Stream) { reset <- s }
	ra, doneA := b.Account("a")
	rb, doneB := b.Account("b")
	ra2, doneA2 := b.Account("a") // a second session of key a shares the account
	s1, s2, s3 := &yamux.Stream{}, &yamux.Stream{}, &yamux.Stream{}
	if !ra.Take(s1, 4) || !ra2.Take(s2, 2) {
		t.Fatal("take within the account refused")
	}
	if ra.Take(s1, 1) {
		t.Fatal("key a went over its 6")
	}
	ra.Put(s1, 3) // a reader took 3
	if b.UsedBy("a") != 3 {
		t.Fatalf("a holds %d, want 3", b.UsedBy("a"))
	}
	if !rb.Take(s3, 6) {
		t.Fatal("key b refused within its share")
	}
	// total 9; b wants 3 more: over the total, the largest stream (s3, b's own) is
	// the one that would be reset, so b's frame is refused
	if rb.Take(s3, 3) {
		t.Fatal("total exceeded")
	}
	rb.Done(s3)
	if b.Used() != 3 {
		t.Fatalf("used %d after Done, want 3", b.Used())
	}
	// a fills up again, then b pushes over the total: a's biggest stream is evicted
	if !ra.Take(s1, 3) || !rb.Take(s3, 3) {
		t.Fatal("refill refused")
	}
	if !rb.Take(s3, 2) { // used 9, +2 > 10: evicts s1 (4 bytes, the largest), then fits
		t.Fatal("eviction did not make room")
	}
	if v := <-reset; v != s1 {
		t.Fatal("the wrong stream was reset")
	}
	if ra.Take(s1, 1) {
		t.Fatal("an evicted stream took more")
	}
	if b.UsedBy("a") != 2 || b.Used() != 7 {
		t.Fatalf("a %d, total %d; want 2 and 7", b.UsedBy("a"), b.Used())
	}
	ra.Done(s1)
	ra2.Done(s2)
	rb.Done(s3)
	doneA()
	doneA2()
	doneB()
	if b.Used() != 0 || len(b.accts) != 0 {
		t.Fatalf("left over: used %d, accounts %d", b.Used(), len(b.accts))
	}
}
