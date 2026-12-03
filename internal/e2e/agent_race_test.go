package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hstun/internal/agent"
	"hstun/internal/client"
	"hstun/internal/config"
)

// The agent races the two paths at start. Afterwards exactly one exit holds the agent's sessions (conns = 2): the racers' probe
// sessions are closed on both sides, the loser's too. The winner is remembered in paths.json and /stats shows the race.
func TestAgentRaceLeavesNoExtraSessions(t *testing.T) {
	a, b, lines := twoExits(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
	}))
	defer srv.Close()
	ag, err := agent.New(agentConfig(t, srv.URL+"/sub/token"), quiet(), "9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	ag.SetRaceStagger(time.Millisecond) // both racers run at the same time
	if err := ag.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = ag.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	waitFor(t, 20*time.Second, func() bool {
		id, _ := ag.Active()
		return id != "" && roundTrip(ag.ForwardAddr("x1").String(), 4096) == nil
	})
	_, name := ag.Active()
	winner, loser := a, b
	if strings.HasSuffix(name, "b") {
		winner, loser = b, a
	}
	// the loser ends with no session, the winner with the agent's two
	waitFor(t, 10*time.Second, func() bool { return loser.srv.Sessions() == 0 && winner.srv.Sessions() == 2 })
	time.Sleep(2 * time.Second)
	if loser.srv.Sessions() != 0 || winner.srv.Sessions() != 2 {
		t.Fatalf("sessions: winner %d, loser %d", winner.srv.Sessions(), loser.srv.Sessions())
	}
	st := ag.Stats()["agent"].(map[string]any)
	race, ok := st["race"].(*agent.RaceInfo)
	if !ok || race.Winner != name || len(race.Racers) != 2 {
		t.Fatalf("race in /stats: %+v", st["race"])
	}
	won := 0
	for _, r := range race.Racers {
		if r.Result == "not_started" {
			t.Fatalf("a racer did not start: %+v", race)
		}
		if r.Result == "won" {
			won++
			if r.ConnectMs <= 0 || r.SoakMs < 0 {
				t.Fatalf("timings %+v", r)
			}
		}
	}
	if won != 1 || race.TotalMs <= 0 {
		t.Fatalf("%+v", race)
	}
	if act := st["active"].(map[string]any); !strings.Contains(act["why"].(string), "raced 2") {
		t.Fatalf("why %v", act["why"])
	}
	// remembered for the network, in paths.json, without a secret
	raw, err := os.ReadFile(filepath.Join(ag.StateDir(), "paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Best map[string]struct{ Path string }
	}
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved.Best) != 1 {
		t.Fatalf("paths.json best: %v %s", err, raw)
	}
	id, _ := ag.Active()
	for _, v := range saved.Best {
		if v.Path != id {
			t.Fatalf("remembered %q, active %q", v.Path, id)
		}
	}
	if strings.Contains(string(raw), "hstun://") {
		t.Fatal("paths.json holds a share line")
	}
}

// RaceProbe on each carrier: it passes, and the exit sees no session afterwards. An exit with probes off (the refusal comes back
// through the session) passes too; a dead address and a cancelled context fail.
func TestRaceProbe(t *testing.T) {
	d := startDirectServer(t, []string{"ws", "http"}, false)
	for _, carrier := range []string{"ws", "http", "chunk"} {
		cfg := d.clientCfg(carrier, 1, d.tunnel, d.certPath)
		r := client.RaceProbe(context.Background(), cfg, quiet(), client.RaceOptions{Carrier: carrier})
		if !r.OK() || r.ConnectMs <= 0 || r.SoakMs <= 0 {
			t.Fatalf("%s: %+v", carrier, r)
		}
		waitFor(t, 5*time.Second, func() bool { return d.srv.Sessions() == 0 })
	}
	off := startDirectServerMut(t, []string{"ws"}, false, 256, func(c *config.ServerFile) { c.Server.DisableProbe = true })
	if r := client.RaceProbe(context.Background(), off.clientCfg("ws", 1, off.tunnel, off.certPath), quiet(), client.RaceOptions{Carrier: "ws"}); !r.OK() {
		t.Fatalf("an exit with probes off must still pass: %+v", r)
	}
	waitFor(t, 5*time.Second, func() bool { return off.srv.Sessions() == 0 })
	if r := client.RaceProbe(context.Background(), d.clientCfg("ws", 1, "127.0.0.1:1", d.certPath), quiet(), client.RaceOptions{Carrier: "ws"}); r.OK() {
		t.Fatal("a dead address passed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := client.RaceProbe(ctx, d.clientCfg("ws", 1, d.tunnel, d.certPath), quiet(), client.RaceOptions{Carrier: "ws"}); r.OK() {
		t.Fatal("a cancelled race passed")
	}
}
