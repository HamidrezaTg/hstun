// Package usage counts the bytes each key or user moves through the exit, keeps
// them across restarts, and decides when a user has used up its data quota.
//
// The numbers are carrier bytes: everything the exit reads from and writes to a
// session's carrier connection (tunnel framing and padding included, TLS and TCP
// headers not), so they come close to what a provider bills but are slightly more
// than the payload.
package usage

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Policy is what users.tsv says about one user besides its key: the quota, the
// reset period and anchor, an expiry that replaces the one in the key, and when
// the usage was last reset by hand.
type Policy struct {
	Name   string
	Quota  uint64 // bytes per period; 0 = no quota
	Period string // "", daily, weekly or monthly
	Anchor time.Time
	// Expires replaces the expiry inside the user's key when ExpiresSet (0 = never).
	Expires    int64
	ExpiresSet bool
	// ResetMark is the Unix time of the last "user reset-usage"; usage counted before it is dropped.
	ResetMark int64
	// Bad is set when the quota or the expiry column holds something that is not a number: the user is refused (ErrPolicyInvalid) instead
	// of silently getting no quota and no expiry override, which is what a typo in the file would otherwise mean.
	Bad bool
}

// ParseUsers reads users.tsv: id, name, created, expires, mbit, quota bytes,
// reset period, anchor date (YYYY-MM-DD), expiry override (Unix seconds), usage
// reset mark. Columns 6 to 10 are optional and "-" or empty means unset, so a
// file with the five old columns is read as before. Lines that do not parse are skipped.
func ParseUsers(path string) (map[string]Policy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]Policy{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r\n")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		c := strings.Split(line, "\t")
		if len(c) < 2 || len(c[0]) != 12 {
			continue
		}
		col := func(i int) string {
			if i >= len(c) {
				return ""
			}
			if s := strings.TrimSpace(c[i]); s != "-" {
				return s
			}
			return ""
		}
		p := Policy{Name: c[1]}
		if v, err := strconv.ParseUint(col(5), 10, 63); err == nil {
			p.Quota = v
		} else if col(5) != "" {
			p.Bad = true
		}
		switch r := col(6); r {
		case "daily", "weekly", "monthly":
			p.Period = r
		}
		if t, err := time.Parse("2006-01-02", col(7)); err == nil {
			p.Anchor = t
		}
		if s := col(8); s != "" {
			if v, err := strconv.ParseInt(s, 10, 64); err == nil && v >= 0 {
				p.Expires, p.ExpiresSet = v, true
			} else {
				p.Bad = true
			}
		}
		if v, err := strconv.ParseInt(col(9), 10, 64); err == nil && v > 0 {
			p.ResetMark = v
		}
		out[strings.ToLower(c[0])] = p
	}
	return out, sc.Err()
}

// Policies is users.tsv kept in memory and re-read when its modification time or size changes.
type Policies struct {
	path string
	now  func() time.Time

	mu    sync.Mutex
	m     map[string]Policy
	mtime time.Time
	size  int64
	last  time.Time
	// Err is the last read error (nil when the file was read); the previous list stays in use.
	err    error
	loaded bool // the file was read successfully at least once
}

// NewPolicies loads path (empty = no policies). A missing file is not an error: no user has a quota until it appears.
func NewPolicies(path string) *Policies {
	p := &Policies{path: path, now: time.Now, m: map[string]Policy{}}
	p.reload(true)
	return p
}

func (p *Policies) reload(force bool) {
	if p.path == "" {
		return
	}
	now := p.now()
	if !force && now.Sub(p.last) < 2*time.Second {
		return
	}
	p.last = now
	st, err := os.Stat(p.path)
	if err != nil {
		p.err = err
		return
	}
	if !force && p.err == nil && st.ModTime().Equal(p.mtime) && st.Size() == p.size {
		return
	}
	m, err := ParseUsers(p.path)
	if err != nil {
		p.err = err
		return
	}
	p.m, p.mtime, p.size, p.err, p.loaded = m, st.ModTime(), st.Size(), nil, true
}

// Get returns the policy of a user id (12 hex characters).
func (p *Policies) Get(id string) (Policy, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reload(false)
	v, ok := p.m[id]
	return v, ok
}

// All returns a copy of every policy.
func (p *Policies) All() map[string]Policy {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reload(false)
	out := make(map[string]Policy, len(p.m))
	for k, v := range p.m {
		out[k] = v
	}
	return out
}

// Unavailable reports that the file exists but has never been read (for example it is not readable by the service account): quotas and
// expiry overrides cannot be enforced, so users are refused until it can be read. A file that does not exist yet is not "unavailable":
// a fresh install has none, and no user has a quota until it appears (the server logs that at start).
func (p *Policies) Unavailable() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reload(false)
	if p.path == "" || p.loaded || p.err == nil || errors.Is(p.err, fs.ErrNotExist) {
		return nil
	}
	return p.err
}

// Missing reports that a users file is configured and does not exist.
func (p *Policies) Missing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path != "" && !p.loaded && errors.Is(p.err, fs.ErrNotExist)
}

// Err is why the file could not be read the last time (nil when it could).
func (p *Policies) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

// Window returns the quota period that contains now: [start, end), in UTC. daily
// starts at 00:00 UTC, weekly every seven days from the anchor (default Monday
// 2024-01-01), monthly on the anchor's day of the month (default the 1st; a
// short month uses its last day). period "" has no window (zero times).
func Window(period string, anchor, now time.Time) (start, end time.Time) {
	now = now.UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch period {
	case "daily":
		return day, day.AddDate(0, 0, 1)
	case "weekly":
		if anchor.IsZero() {
			anchor = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		a := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, time.UTC)
		n := int(day.Sub(a).Hours()/24) / 7
		if day.Before(a) && int(day.Sub(a).Hours()/24)%7 != 0 {
			n--
		}
		start = a.AddDate(0, 0, 7*n)
		return start, start.AddDate(0, 0, 7)
	case "monthly":
		d := 1
		if !anchor.IsZero() {
			d = anchor.Day()
		}
		at := func(y int, m time.Month) time.Time {
			last := time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
			return time.Date(y, m, min(d, last), 0, 0, 0, 0, time.UTC)
		}
		start = at(now.Year(), now.Month())
		if start.After(now) {
			start = at(now.Year(), now.Month()-1)
		}
		end = at(start.Year(), start.Month()+1)
		return start, end
	}
	return time.Time{}, time.Time{}
}
