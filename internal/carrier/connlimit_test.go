package carrier

import (
	"context"
	"sync"
	"testing"
	"time"
)

// limitClock drives a limiter without sleeping.
type limitClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *limitClock) now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.t }
func (f *limitClock) add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

func TestConnLimiterBurstThenRate(t *testing.T) {
	clk := &limitClock{t: time.Unix(1000, 0)}
	l := NewConnLimiter(6, 12)
	l.now, l.last = clk.now, clk.now()
	for i := 0; i < 12; i++ {
		if d := l.reserve(); d != 0 {
			t.Fatalf("token %d of the burst waits %v", i, d)
		}
	}
	// The 13th waits one token time, the 14th two: callers queue behind each other.
	d13, d14 := l.reserve(), l.reserve()
	if d13 < 160*time.Millisecond || d13 > 170*time.Millisecond || d14 < 330*time.Millisecond || d14 > 340*time.Millisecond {
		t.Fatalf("waits after the burst: %v, %v (want about 167 ms and 333 ms)", d13, d14)
	}
	// After a long idle the bucket refills to the burst and no more.
	clk.add(time.Hour)
	free := 0
	for l.reserve() == 0 {
		free++
	}
	if free != 12 {
		t.Fatalf("%d free tokens after idling, want the burst of 12", free)
	}
}

func TestConnLimiterNilAndCancel(t *testing.T) {
	var l *ConnLimiter
	if err := l.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if NewConnLimiter(0, 12) != nil {
		t.Fatal("rate 0 must mean no limiter")
	}
	l = NewConnLimiter(1, 1)
	_ = l.Wait(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx); err == nil {
		t.Fatal("a wait of 1 s ended within 20 ms")
	}
	// The cancelled wait returned its token: the next one waits about 1 s, not 2.
	if d := l.reserve(); d > 1100*time.Millisecond {
		t.Fatalf("token of a cancelled wait was not returned (next wait %v)", d)
	}
}

func TestConnLimiterRealRate(t *testing.T) {
	l := NewConnLimiter(50, 5)
	start := time.Now()
	for i := 0; i < 30; i++ {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// 30 tokens: 5 free, 25 at 50/s = 0.5 s.
	if el := time.Since(start); el < 400*time.Millisecond || el > 900*time.Millisecond {
		t.Fatalf("30 tokens took %v, want about 500 ms", el)
	}
}

func TestRangesPickInside(t *testing.T) {
	r := IntRange{8, 32}
	seen := map[int]bool{}
	for i := 0; i < 2000; i++ {
		v := r.Pick()
		if v < 8 || v > 32 {
			t.Fatalf("pick %d outside 8-32", v)
		}
		seen[v] = true
	}
	if len(seen) < 20 {
		t.Fatalf("only %d distinct values in 2000 picks", len(seen))
	}
	d := DurRange{15 * time.Second, 20 * time.Second}
	for i := 0; i < 1000; i++ {
		if v := d.Pick(); v < d.Min || v > d.Max {
			t.Fatalf("pick %v outside the range", v)
		}
	}
	if (IntRange{5, 5}).Pick() != 5 || (DurRange{time.Second, time.Second}).Pick() != time.Second {
		t.Fatal("a fixed range must return its value")
	}
}
