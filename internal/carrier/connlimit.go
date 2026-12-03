package carrier

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// ConnLimiter is a token bucket for new TCP/TLS connections: a client dials at
// most Rate connections per second on average, with bursts up to Burst. Wait
// blocks until a token is free, so requests slow down instead of failing. A nil
// limiter lets everything through. One limiter is shared by every session and
// every pool of a client (client-wide), warm-pool dials included.
type ConnLimiter struct {
	mu     sync.Mutex
	rate   float64 // tokens per second
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time // tests
}

// NewConnLimiter returns a limiter for rate connections per second and bursts of
// burst; rate <= 0 returns nil (no cap).
func NewConnLimiter(rate float64, burst int) *ConnLimiter {
	if rate <= 0 {
		return nil
	}
	if burst < 1 {
		burst = 1
	}
	l := &ConnLimiter{rate: rate, burst: float64(burst), tokens: float64(burst), now: time.Now}
	l.last = l.now()
	return l
}

// reserve takes a token and returns how long the caller must wait for it (the
// bucket may go negative: later callers queue behind earlier ones).
func (l *ConnLimiter) reserve() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rate)
	l.last = now
	l.tokens--
	if l.tokens >= 0 {
		return 0
	}
	return time.Duration(-l.tokens / l.rate * float64(time.Second))
}

// give returns a token that was reserved but not used (the wait was cancelled).
func (l *ConnLimiter) give() {
	l.mu.Lock()
	l.tokens = min(l.burst, l.tokens+1)
	l.mu.Unlock()
}

// Wait blocks until a new connection may be dialed, or ctx ends (then it returns
// ctx.Err() and the token goes back).
func (l *ConnLimiter) Wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	d := l.reserve()
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		l.give()
		return ctx.Err()
	}
}

// IntRange is an inclusive range of integers; a connection picks its value at random.
type IntRange struct{ Min, Max int }

// Pick returns a uniformly random value in the range (Min if the range is empty or fixed).
func (r IntRange) Pick() int {
	if r.Max <= r.Min {
		return r.Min
	}
	return r.Min + rand.IntN(r.Max-r.Min+1)
}

// DurRange is an inclusive range of durations.
type DurRange struct{ Min, Max time.Duration }

// Pick returns a uniformly random duration in the range.
func (r DurRange) Pick() time.Duration {
	if r.Max <= r.Min {
		return r.Min
	}
	return r.Min + time.Duration(rand.Int64N(int64(r.Max-r.Min)+1))
}
