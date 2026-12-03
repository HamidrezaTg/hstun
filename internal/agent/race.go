package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"hstun/internal/client"
	"hstun/internal/paths"
)

const (
	// raceBudget bounds a whole race: a racer needs a handshake and one echo, and a path that takes longer is no good as a first choice.
	raceBudget = 25 * time.Second
	// stableAfter: a path that stayed connected this long is remembered for the network, race or not.
	stableAfter = time.Minute
)

// RacerInfo is one racer's part of a race, for /stats.
type RacerInfo struct {
	Path      string `json:"path"`
	Carrier   string `json:"carrier"`
	StartedMs int64  `json:"started_ms"`           // when it started, from the start of the race
	ConnectMs int    `json:"connect_ms,omitempty"` // carrier handshake and session set-up
	SoakMs    int    `json:"soak_ms,omitempty"`    // the echo through the session
	Result    string `json:"result"`               // won, lost (another one won first), failed, not_started
	Err       string `json:"err,omitempty"`
}

// RaceInfo is the last race, for /stats.
type RaceInfo struct {
	At      time.Time   `json:"at"`
	Why     string      `json:"why"`
	Winner  string      `json:"winner,omitempty"` // empty when nobody passed
	TotalMs int64       `json:"total_ms"`
	Racers  []RacerInfo `json:"racers"`
}

// carriersOf is the carriers one path's racer tries in turn: its own, or with "auto" ws, http and chunk.
func carriersOf(carrier string) []string {
	if carrier == "auto" {
		return []string{"ws", "http", "chunk"}
	}
	return []string{carrier}
}

func shortErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 120 {
		s = s[:120] + "..."
	}
	return s
}

// racePath runs the racer of one path: carrier handshake and one echo, session closed again on return.
func (a *Agent) racePath(ctx context.Context, p paths.Path) client.RaceResult {
	net := a.netFn()
	a.mu.Lock()
	stored := a.st.Edges.Stored(net, p.ID)
	a.mu.Unlock()
	cfg, err := ConfigFor(a.cfg, p, stored)
	if err != nil {
		return client.RaceResult{Err: err.Error()}
	}
	var res client.RaceResult
	for _, c := range carriersOf(cfg.Client.Carrier) {
		res = client.RaceProbe(ctx, cfg, a.log, client.RaceOptions{Carrier: c})
		if res.OK() || ctx.Err() != nil {
			break
		}
	}
	return res
}

// race starts the candidates one after another, RaceStagger apart (the next one earlier when every earlier one has already failed),
// and returns the first that connects and passes its echo; the others are cancelled and their sessions closed before it returns.
// ok is false when none passed (or ctx ended). One candidate is not raced.
func (a *Agent) race(ctx context.Context, cands []paths.Path, why string) (win paths.Path, ok bool) {
	if len(cands) == 0 {
		return paths.Path{}, false
	}
	if len(cands) == 1 {
		return cands[0], true
	}
	a.mu.Lock()
	stagger := a.raceStagger
	a.mu.Unlock()
	if stagger <= 0 {
		stagger = paths.RaceStagger
	}
	racer := a.racer
	if racer == nil {
		racer = a.racePath
	}
	rctx, cancel := context.WithTimeout(ctx, raceBudget)
	defer cancel()
	t0 := time.Now()
	info := &RaceInfo{At: t0, Why: why, Racers: make([]RacerInfo, len(cands))}
	type done struct {
		i   int
		res client.RaceResult
	}
	results := make(chan done, len(cands))
	var wg sync.WaitGroup
	var imu sync.Mutex
	for i, p := range cands {
		info.Racers[i] = RacerInfo{Path: p.Name, Carrier: p.Carrier, Result: "not_started"}
	}
	started, outstanding := 0, 0
	launch := func() {
		i, p := started, cands[started]
		started++
		outstanding++
		imu.Lock()
		info.Racers[i].StartedMs = time.Since(t0).Milliseconds()
		info.Racers[i].Result = "lost"
		imu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- done{i, racer(rctx, p)}
		}()
	}
	a.mu.Lock()
	a.racing = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.racing = false
		a.mu.Unlock()
	}()
	launch()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	winner := -1
loop:
	for outstanding > 0 || started < len(cands) {
		select {
		case d := <-results:
			outstanding--
			r := &info.Racers[d.i]
			r.ConnectMs, r.SoakMs = int(d.res.ConnectMs+0.5), int(d.res.SoakMs+0.5)
			if d.res.OK() {
				r.Result, winner = "won", d.i
				break loop
			}
			r.Result, r.Err = "failed", shortErr(d.res.Err)
			if outstanding == 0 && started < len(cands) {
				launch()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if started < len(cands) {
				launch()
				timer.Reset(stagger)
			}
		case <-rctx.Done():
			break loop
		}
	}
	cancel()
	wg.Wait() // every racer has closed its session now
	// racers that finished while the winner was being picked: one that passed too lost anyway; one that failed for its own reason failed
	close(results)
	for d := range results {
		r := &info.Racers[d.i]
		r.ConnectMs, r.SoakMs = int(d.res.ConnectMs+0.5), int(d.res.SoakMs+0.5)
		if !d.res.OK() && !isCancel(d.res.Err) {
			r.Result, r.Err = "failed", shortErr(d.res.Err)
		}
	}
	info.TotalMs = time.Since(t0).Milliseconds()
	if winner >= 0 {
		win, ok = cands[winner], true
		info.Winner = win.Name
	}
	a.mu.Lock()
	a.lastRace = info
	a.mu.Unlock()
	a.logRace(info)
	return win, ok
}

func isCancel(s string) bool {
	return s == context.Canceled.Error() || s == context.DeadlineExceeded.Error()
}

func (a *Agent) logRace(info *RaceInfo) {
	var parts []string
	for _, r := range info.Racers {
		s := fmt.Sprintf("%s=%s", r.Path, r.Result)
		if r.ConnectMs > 0 {
			s += fmt.Sprintf("(start %dms, connect %dms, soak %dms)", r.StartedMs, r.ConnectMs, r.SoakMs)
		} else if r.Result != "not_started" {
			s += fmt.Sprintf("(start %dms)", r.StartedMs)
		}
		parts = append(parts, s)
	}
	if info.Winner == "" {
		a.log.Warn("path race: no path passed", "total_ms", info.TotalMs, "racers", strings.Join(parts, "; "))
		return
	}
	a.log.Info("path race", "winner", info.Winner, "total_ms", info.TotalMs, "racers", strings.Join(parts, "; "))
}

// connectTo makes the path to run out of the candidates: it races them, remembers the winner for the network, and starts it. When
// nobody passes, the first candidate is started anyway (the old behaviour: its client keeps trying and the failover moves on).
func (a *Agent) connectTo(ctx context.Context, cands []paths.Path, why string) error {
	if len(cands) == 0 {
		return fmt.Errorf("agent: the subscription has no usable path")
	}
	p, ok := a.race(ctx, cands, why)
	if ctx.Err() != nil {
		return nil
	}
	if len(cands) > 1 {
		if ok {
			why += fmt.Sprintf(" (raced %d, %s won)", len(cands), p.Name)
			a.remember(p.ID, a.lastRaceMs())
		} else {
			why += fmt.Sprintf(" (raced %d, none passed)", len(cands))
			p = cands[0]
		}
	}
	return a.start(ctx, p, why)
}

func (a *Agent) lastRaceMs() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastRace == nil {
		return 0
	}
	for _, r := range a.lastRace.Racers {
		if r.Result == "won" {
			return r.ConnectMs + r.SoakMs
		}
	}
	return 0
}

// remember stores id as the path that worked on the current network.
func (a *Agent) remember(id string, ms int) {
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.st.Best.Remember(net, id, ms, time.Now().UnixMilli())
	a.saveLocked()
}

// forget drops id from the memory of the current network (it stopped working there).
func (a *Agent) forget(id string) {
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	if p, ok := a.st.Best[net]; ok && p.Path == id {
		a.st.Best.Forget(net, id)
		a.saveLocked()
	}
}

// candidates are the paths a connect races now: see paths.Candidates. exclude: ids not to use.
func (a *Agent) candidates(exclude map[string]bool, useLast bool) []paths.Path {
	net := a.netFn()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pin := a.cfg.Client.Path; pin != "" && !paths.IsPinned(a.group, pin) && !a.asked {
		a.asked = true
		a.log.Warn("path = " + fmt.Sprintf("%q", pin) + " names no path of this server; using the best one (see: hstun sub paths)")
	}
	last := ""
	if useLast {
		last, _ = a.st.Best.Get(net, time.Now().UnixMilli())
	}
	return paths.Candidates(a.group, a.cfg.Client.Path, a.pingCopy(), a.speedsCopy(), last, exclude, paths.RaceMax)
}

// SetRaceStagger changes the delay between the starts of the racers (tests; 0 = paths.RaceStagger).
func (a *Agent) SetRaceStagger(d time.Duration) {
	a.mu.Lock()
	a.raceStagger = d
	a.mu.Unlock()
}
