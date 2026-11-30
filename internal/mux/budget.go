package mux

import (
	"sync"
	"sync/atomic"

	"github.com/hashicorp/yamux"
)

// Budget bounds the bytes an exit holds for streams whose target does not read:
// yamux lets the peer push up to a whole window (2 MiB) per stream, and a
// target that accepts and never reads would otherwise pin that much per stream,
// enough for one key to get the exit killed by its memory limit.
//
// The bytes are counted per account (a key or user: all its sessions share one)
// and in total. A frame that would take an account over its share is dropped
// and its stream reset (the key only hurts itself). A frame that would take the
// total over is accepted after the stream holding the most, whoever it belongs
// to, is reset: under attack that is the attacker's stream, not the small
// buffers of everyone else.
type Budget struct {
	total, perAccount int64

	mu    sync.Mutex
	used  int64
	accts map[string]*account

	// OnRefuse, when set, hears every stream reset by the budget (account key,
	// and whether the total was the limit). It must not block.
	OnRefuse func(key string, total bool)
	refused  atomic.Int64
	reset    func(*yamux.Stream) // tests replace it
}

type account struct {
	b       *Budget
	key     string
	used    int64
	refs    int
	streams map[*yamux.Stream]*held
}

type held struct {
	n       int64
	evicted bool
}

// NewBudget makes a budget of total bytes, perAccount for each account
// (0 = no cap at that level).
func NewBudget(total, perAccount int64) *Budget {
	return &Budget{total: total, perAccount: perAccount, accts: map[string]*account{},
		reset: func(s *yamux.Stream) { _ = s.Reset() }}
}

// Account returns the budget of one session of key and the function to call
// when the session ended. Sessions of the same key share the account.
func (b *Budget) Account(key string) (yamux.RecvBudget, func()) {
	b.mu.Lock()
	a := b.accts[key]
	if a == nil {
		a = &account{b: b, key: key, streams: map[*yamux.Stream]*held{}}
		b.accts[key] = a
	}
	a.refs++
	b.mu.Unlock()
	var once sync.Once
	return a, func() {
		once.Do(func() {
			b.mu.Lock()
			a.refs--
			b.dropLocked(a)
			b.mu.Unlock()
		})
	}
}

func (b *Budget) dropLocked(a *account) {
	if a.refs <= 0 && len(a.streams) == 0 && b.accts[a.key] == a {
		delete(b.accts, a.key)
	}
}

// Used is the number of bytes held now.
func (b *Budget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// UsedBy is the number of bytes one account holds now.
func (b *Budget) UsedBy(key string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if a := b.accts[key]; a != nil {
		return a.used
	}
	return 0
}

// Refused counts the streams reset by the budget.
func (b *Budget) Refused() int64 { return b.refused.Load() }

func (b *Budget) refuse(key string, total bool) {
	b.refused.Add(1)
	if f := b.OnRefuse; f != nil {
		f(key, total)
	}
}

// largestLocked finds the stream holding the most bytes, in any account.
func (b *Budget) largestLocked() (*account, *yamux.Stream, *held) {
	var ba *account
	var bs *yamux.Stream
	var bh *held
	for _, a := range b.accts {
		for s, h := range a.streams {
			if !h.evicted && h.n > 0 && (bh == nil || h.n > bh.n) {
				ba, bs, bh = a, s, h
			}
		}
	}
	return ba, bs, bh
}

func (a *account) Take(s *yamux.Stream, n int) bool {
	b := a.b
	k := int64(n)
	b.mu.Lock()
	h := a.streams[s]
	if h != nil && h.evicted {
		b.mu.Unlock()
		return false
	}
	if b.perAccount > 0 && a.used+k > b.perAccount {
		b.mu.Unlock()
		b.refuse(a.key, false)
		return false
	}
	var victims []*yamux.Stream
	for b.total > 0 && b.used+k > b.total {
		va, vs, vh := b.largestLocked()
		if vs == nil || vs == s {
			b.mu.Unlock()
			b.refuse(a.key, true)
			for _, v := range victims {
				go b.reset(v)
			}
			return false
		}
		va.used -= vh.n
		b.used -= vh.n
		vh.n, vh.evicted = 0, true
		victims = append(victims, vs)
		b.refused.Add(1)
		if f := b.OnRefuse; f != nil {
			defer f(va.key, true)
		}
	}
	if h == nil {
		h = &held{}
		a.streams[s] = h
	}
	h.n += k
	a.used += k
	b.used += k
	b.mu.Unlock()
	// Reset outside the lock: it gives the budget back through Done.
	for _, v := range victims {
		go b.reset(v)
	}
	return true
}

func (a *account) Put(s *yamux.Stream, n int) {
	b := a.b
	b.mu.Lock()
	if h := a.streams[s]; h != nil && !h.evicted {
		k := min(int64(n), h.n)
		h.n -= k
		a.used -= k
		b.used -= k
	}
	b.mu.Unlock()
}

func (a *account) Done(s *yamux.Stream) {
	b := a.b
	b.mu.Lock()
	if h := a.streams[s]; h != nil {
		if !h.evicted {
			a.used -= h.n
			b.used -= h.n
		}
		delete(a.streams, s)
		b.dropLocked(a)
	}
	b.mu.Unlock()
}

// WithRecvBudget makes the session account its unread stream data to rb.
func WithRecvBudget(rb yamux.RecvBudget) Option {
	return func(c *yamux.Config) { c.RecvBudget = rb }
}
