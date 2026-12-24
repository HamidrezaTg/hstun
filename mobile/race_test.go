package mobile

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"strings"

	"hstun/internal/client"
	"hstun/internal/pair"
)

func TestRaceFirstTakesTheFirstThatPasses(t *testing.T) {
	out := []raceOut{{Result: "not_started"}, {Result: "not_started"}, {Result: "not_started"}}
	delays := []time.Duration{500 * time.Millisecond, 20 * time.Millisecond, 20 * time.Millisecond}
	var cancelled [3]bool
	run := func(i int, ctx context.Context) client.RaceResult {
		select {
		case <-time.After(delays[i]):
			return client.RaceResult{ConnectMs: 10, SoakMs: 5}
		case <-ctx.Done():
			cancelled[i] = true
			return client.RaceResult{Err: ctx.Err().Error()}
		}
	}
	// stagger 50 ms: racer 0 starts at 0 and would finish at 500 ms, racer 1 starts at 50 ms and finishes at 70 ms
	w := raceFirst(3, out, 50*time.Millisecond, run)
	if w != 1 {
		t.Fatalf("winner = %d, want 1 (racers: %+v)", w, out)
	}
	if out[1].Result != "won" || out[0].Result != "lost" || out[2].Result != "lost" && out[2].Result != "not_started" {
		t.Fatalf("results: %+v", out)
	}
	if !cancelled[0] {
		t.Fatal("the slow racer was not cancelled")
	}
}

func TestRaceFirstStartsTheNextAtOnceWhenEveryEarlierOneFailed(t *testing.T) {
	out := []raceOut{{}, {}}
	t0 := time.Now()
	run := func(i int, ctx context.Context) client.RaceResult {
		if i == 0 {
			return client.RaceResult{Err: "refused"}
		}
		return client.RaceResult{ConnectMs: 1}
	}
	w := raceFirst(2, out, 10*time.Second, run)
	if w != 1 || time.Since(t0) > 2*time.Second {
		t.Fatalf("winner %d after %v: the second racer should start as soon as the first failed", w, time.Since(t0))
	}
	if out[0].Result != "failed" || out[0].Err != "refused" {
		t.Fatalf("out[0] = %+v", out[0])
	}
}

func TestRaceFirstNobodyPasses(t *testing.T) {
	out := []raceOut{{}, {}}
	w := raceFirst(2, out, time.Millisecond, func(i int, ctx context.Context) client.RaceResult { return client.RaceResult{Err: "dial tcp: refused"} })
	if w != -1 || out[0].Result != "failed" || out[1].Result != "failed" {
		t.Fatalf("w=%d out=%+v", w, out)
	}
}

func TestRacePathsRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "{}", "[]", "[1]"} {
		var m map[string]any
		if err := json.Unmarshal([]byte(RacePaths(in, 0, nil)), &m); err != nil || m["error"] == nil {
			t.Fatalf("%q: %v", in, m)
		}
	}
}

func TestRacePathsOneProfileIsNotRaced(t *testing.T) {
	p, _ := json.Marshal(map[string]any{"code": testPairCode(t)})
	var m struct {
		Winner int       `json:"winner"`
		Racers []raceOut `json:"racers"`
		Error  string    `json:"error"`
	}
	if err := json.Unmarshal([]byte(RacePaths("["+string(p)+"]", 0, nil)), &m); err != nil || m.Error != "" {
		t.Fatalf("%v %s", err, m.Error)
	}
	if m.Winner != 0 || len(m.Racers) != 1 || m.Racers[0].Result != "won" {
		t.Fatalf("%+v", m)
	}
}

func TestRacePathsDeadServersGiveNoWinner(t *testing.T) {
	var list []json.RawMessage
	for _, c := range []string{"chunk", "ws"} {
		list = append(list, json.RawMessage(`{"code":"`+testPairCodeAt(t, "127.0.0.1:1", c)+`"}`))
	}
	b, _ := json.Marshal(list)
	t0 := time.Now()
	var m struct {
		Winner int       `json:"winner"`
		Racers []raceOut `json:"racers"`
		Error  string    `json:"error"`
	}
	if err := json.Unmarshal([]byte(RacePaths(string(b), 10, nil)), &m); err != nil || m.Error != "" {
		t.Fatalf("%v %s", err, m.Error)
	}
	if m.Winner != -1 || len(m.Racers) != 2 || m.Racers[0].Result != "failed" || m.Racers[1].Result != "failed" || m.Racers[0].Err == "" {
		t.Fatalf("%+v", m)
	}
	if time.Since(t0) > 20*time.Second {
		t.Fatalf("took %v", time.Since(t0))
	}
}

func testPairCodeAt(t *testing.T, server, carrier string) string {
	t.Helper()
	c := &pair.Code{Server: server, Carrier: carrier, TLS: "system", Secret: strings.Repeat("ab", 32)}
	return c.String()
}
