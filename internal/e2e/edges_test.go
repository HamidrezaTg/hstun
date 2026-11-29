package e2e

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := l.Addr().String()
	_ = l.Close()
	return a
}

// connect as a list: the first address is dead, the client fails over to the
// second one; /stats shows the address in use, its score, the chunk sizes and the
// session end reasons.
func TestConnectListFailsOverAndStatsShowIt(t *testing.T) {
	d := startDirectServer(t, []string{"ws", "http"}, false)
	dead := freeAddr(t) // nothing listens: connection refused
	_, port, _ := net.SplitHostPort(d.tunnel)
	admin := freeAddr(t)
	cfg := d.clientCfg("chunk", 1, net.JoinHostPort("localhost", port), d.certPath)
	cfg.Client.Connect = config.AddrList{dead, d.tunnel}
	cfg.Client.AdminListen = admin
	c, err := client.New(cfg, d.log)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, 30*time.Second, func() bool { return c.Sessions() >= 1 })
	if got := c.Edges().Pick(); got != d.tunnel {
		t.Fatalf("in use: %s, want %s", got, d.tunnel)
	}
	if err := roundTrip(c.ForwardAddr("x1").String(), 128<<10); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + admin + "/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st struct {
		Edge     string  `json:"edge"`
		Score    float64 `json:"edge_score_ms"`
		Switches int64   `json:"edge_switches"`
		Edges    []struct {
			Addr  string `json:"addr"`
			InUse bool   `json:"in_use"`
			Fail  int64  `json:"fail"`
		} `json:"edges"`
	}
	var raw map[string]any
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(raw)
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	if st.Edge != d.tunnel || st.Score <= 0 || st.Switches < 1 || len(st.Edges) != 2 || st.Edges[0].Fail == 0 || !st.Edges[1].InUse {
		t.Fatalf("edge stats: %s", b)
	}
	ch, ok := raw["chunk"].(map[string]any)
	if !ok || ch["up"] == nil || ch["configured_up"] == nil || ch["shrinks"] == nil || ch["grows"] == nil {
		t.Fatalf("chunk stats: %s", b)
	}
	if _, ok := raw["session_ends"]; !ok {
		t.Fatalf("no session_ends: %s", b)
	}
}

// hstun edges: a live address ranks first with no loss, a dead one last.
func TestScanEdges(t *testing.T) {
	d := startDirectServer(t, []string{"ws", "http"}, false)
	dead := freeAddr(t)
	_, port, _ := net.SplitHostPort(d.tunnel)
	cfg := d.clientCfg("chunk", 1, net.JoinHostPort("localhost", port), d.certPath)
	res, err := client.ScanEdges(context.Background(), cfg, []string{dead, d.tunnel}, 2, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Addr != d.tunnel || res[0].Loss != 0 || res[0].Median <= 0 || res[1].OK != 0 || res[1].Err == "" {
		t.Fatalf("%+v", res)
	}
	if s := client.Suggest(res, 3); len(s) != 1 || s[0] != d.tunnel {
		t.Fatalf("suggest %v", s)
	}
}
