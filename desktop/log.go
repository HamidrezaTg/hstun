package desktop

import (
	"encoding/json"
	"sync"

	"hstun/mobile"
)

// logKeep is how many lines wait for the app at most; older ones are dropped.
const logKeep = 500

type ring struct {
	mu    sync.Mutex
	lines []string
	lost  int
}

func (r *ring) Log(level, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) >= logKeep {
		r.lines = r.lines[1:]
		r.lost++
	}
	r.lines = append(r.lines, level+" "+msg)
}

func (r *ring) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.lines
	if r.lost > 0 {
		out = append([]string{"WARN log lines dropped before the app read them"}, out...)
		r.lost = 0
	}
	r.lines = nil
	return out
}

var logs = &ring{}

func init() { mobile.SetLogger(logs) }

// LogPoll returns the log lines since the last call as a JSON array of
// "LEVEL message" strings (the app adds the time).
func LogPoll() string {
	l := logs.take()
	if l == nil {
		l = []string{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}
