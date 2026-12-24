package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"hstun/internal/client"
)

const (
	// raceBudget bounds a whole RacePaths call: a racer needs a handshake and one echo.
	raceBudget = 25 * time.Second
	// raceStagger is the delay between the starts of the racers (happy eyeballs): a later one starts only when nobody has won yet.
	raceStagger = 250 * time.Millisecond
	// raceMax is how many profiles one call races at most.
	raceMax = 4
)

// raceOut is one racer in RacePaths' answer.
type raceOut struct {
	Index     int    `json:"i"`
	Result    string `json:"result"` // won, lost, failed, not_started
	Carrier   string `json:"carrier,omitempty"`
	ConnectMs int    `json:"connect_ms,omitempty"`
	SoakMs    int    `json:"soak_ms,omitempty"`
	Err       string `json:"err,omitempty"`
}

// RacePaths races the carrier handshakes of several paths and says which connects first: the app's connect to a server with
// several paths (see Wave 1 in docs/android-client-plan.md). profilesJSON is a JSON array of profiles, as the other calls take one,
// best candidate first. The racers start raceStagger apart (the next one earlier when every earlier one has failed); the first that
// completes a handshake and passes one echo through its session wins, the others are cancelled and their sessions closed before
// the call returns. No user traffic can reach a racer's session. One profile is not raced. staggerMs <= 0 means the default.
//
// It returns {"winner": index, "racers": [{"i", "result", "carrier", "connect_ms", "soak_ms", "err"}]}; winner is -1 when nobody
// passed. A profile that cannot be read makes the whole answer {"error"}. Never logs a profile or an address.
func RacePaths(profilesJSON string, staggerMs int, prot Protector) string {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(profilesJSON), &raw); err != nil {
		return errJSON(errors.New("RacePaths: expected a JSON array of profiles"))
	}
	if len(raw) == 0 {
		return errJSON(errors.New("RacePaths: no profiles"))
	}
	if len(raw) > raceMax {
		raw = raw[:raceMax]
	}
	type racer struct {
		cfg  func(ctx context.Context) client.RaceResult
		name string
	}
	racers := make([]racer, len(raw))
	for i, r := range raw {
		cfg, p, err := buildConfig(string(r))
		if err != nil {
			return errJSON(err)
		}
		control, resolver := dialHooks(p, prot)
		carriers := []string{cfg.Client.Carrier}
		if cfg.Client.Carrier == "auto" {
			carriers = []string{"ws", "http", "chunk"}
		}
		racers[i] = racer{name: cfg.Client.Carrier, cfg: func(ctx context.Context) client.RaceResult {
			var res client.RaceResult
			for _, c := range carriers {
				res = client.RaceProbe(ctx, cfg, logger(), client.RaceOptions{Carrier: c, Control: control, Resolver: resolver})
				if res.OK() || ctx.Err() != nil {
					break
				}
			}
			return res
		}}
	}
	out := make([]raceOut, len(racers))
	for i := range out {
		out[i] = raceOut{Index: i, Result: "not_started", Carrier: racers[i].name}
	}
	winner := -1
	if len(racers) == 1 {
		winner = 0 // nothing to race
		out[0].Result = "won"
	} else {
		stagger := time.Duration(staggerMs) * time.Millisecond
		if staggerMs <= 0 {
			stagger = raceStagger
		}
		winner = raceFirst(len(racers), out, stagger, func(i int, ctx context.Context) client.RaceResult { return racers[i].cfg(ctx) })
	}
	b, _ := json.Marshal(map[string]any{"winner": winner, "racers": out})
	return string(b)
}

// raceFirst runs the racers (see RacePaths), fills out and returns the winner's index or -1.
func raceFirst(n int, out []raceOut, stagger time.Duration, run func(i int, ctx context.Context) client.RaceResult) int {
	ctx, cancel := context.WithTimeout(context.Background(), raceBudget)
	defer cancel()
	type done struct {
		i   int
		res client.RaceResult
	}
	results := make(chan done, n)
	var wg sync.WaitGroup
	var mu sync.Mutex
	started, outstanding := 0, 0
	launch := func() {
		i := started
		started++
		outstanding++
		mu.Lock()
		out[i].Result = "lost"
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- done{i, run(i, ctx)}
		}()
	}
	launch()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	winner := -1
loop:
	for outstanding > 0 || started < n {
		select {
		case d := <-results:
			outstanding--
			out[d.i].ConnectMs, out[d.i].SoakMs = int(d.res.ConnectMs+0.5), int(d.res.SoakMs+0.5)
			if d.res.OK() {
				out[d.i].Result, winner = "won", d.i
				break loop
			}
			out[d.i].Result, out[d.i].Err = "failed", shortErr(d.res.Err)
			if outstanding == 0 && started < n {
				launch()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if started < n {
				launch()
				timer.Reset(stagger)
			}
		case <-ctx.Done():
			break loop
		}
	}
	cancel()
	wg.Wait() // every racer has closed its session now
	close(results)
	for d := range results {
		out[d.i].ConnectMs, out[d.i].SoakMs = int(d.res.ConnectMs+0.5), int(d.res.SoakMs+0.5)
		if !d.res.OK() && d.res.Err != context.Canceled.Error() && d.res.Err != context.DeadlineExceeded.Error() {
			out[d.i].Result, out[d.i].Err = "failed", shortErr(d.res.Err)
		}
	}
	return winner
}

func shortErr(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}
