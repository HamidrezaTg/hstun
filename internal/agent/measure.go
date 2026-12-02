package agent

import (
	"context"
	"net"
	"sync"
	"time"

	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/paths"
)

const (
	pingTries   = 3
	pingTimeout = 4 * time.Second
	pingBudget  = 15 * time.Second
	// measureEvery: pings are repeated, and speed results older than 48 h measured again.
	measureEvery = 6 * time.Hour
	speedBudget  = 20 * time.Second
	speedWindow  = 6 * time.Second
)

// pingPath times TLS handshakes to the path's edges (or its server name): the median of the good tries of the best address.
func (a *Agent) pingPath(ctx context.Context, p paths.Path) paths.Ping {
	cfg, err := ConfigFor(a.cfg, p, nil)
	if err != nil {
		return paths.Ping{}
	}
	targets := append([]string(nil), cfg.Client.Connect...)
	if len(targets) > 4 {
		targets = targets[:4]
	}
	if len(targets) == 0 {
		targets = []string{cfg.Client.Server}
	}
	for i, t := range targets {
		if _, _, err := net.SplitHostPort(t); err != nil {
			targets[i] = net.JoinHostPort(t, "443")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, pingBudget)
	defer cancel()
	res, _ := client.ScanEdgesDial(ctx, cfg, targets, pingTries, pingTimeout, nil, nil)
	if len(res) == 0 || res[0].OK == 0 {
		return paths.Ping{}
	}
	return paths.Ping{Ms: int(res[0].Median + 0.5), OK: true}
}

// measurePings pings every path of the subscription (4 at a time).
func (a *Agent) measurePings(ctx context.Context) {
	a.mu.Lock()
	all := append([]paths.Path(nil), a.all...)
	a.mu.Unlock()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, p := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := a.pingPath(ctx, p)
			if ctx.Err() != nil {
				return
			}
			a.mu.Lock()
			a.ping[p.ID] = r
			a.mu.Unlock()
		}()
	}
	wg.Wait()
}

// speedBytes is the data cap of one speed test (both directions together).
func (a *Agent) speedBytes() int {
	n, err := config.ParseBytes(a.cfg.Client.SpeedBytes)
	if err != nil || n <= 0 {
		return 5 << 20
	}
	return int(n)
}

// speedOnce measures path p (through the given edges when connect is not empty) with at most the configured data: half per
// direction, at least 64 KB. With carrier "auto" it tries ws, http, chunk in turn until one connects. Tests run one at a time.
func (a *Agent) speedOnce(ctx context.Context, p paths.Path, connect []string) (client.SpeedResult, bool) {
	cfg, err := ConfigFor(a.cfg, p, connect)
	if err != nil {
		return client.SpeedResult{Err: err.Error()}, false
	}
	a.speedGate.Lock()
	defer a.speedGate.Unlock()
	ctx, cancel := context.WithTimeout(ctx, speedBudget)
	defer cancel()
	carriers := []string{cfg.Client.Carrier}
	if cfg.Client.Carrier == "auto" {
		carriers = []string{"ws", "http", "chunk"}
	}
	perDir := max(a.speedBytes()/2, 64<<10)
	var res client.SpeedResult
	for _, c := range carriers {
		res = client.SpeedTest(ctx, cfg, a.log, client.SpeedOptions{Carrier: c, Bytes: perDir, Window: speedWindow})
		if res.Err == "" || ctx.Err() != nil || res.ConnectMs > 0 {
			break
		}
	}
	return res, res.Err == ""
}

// measureSpeeds speed-tests the speed_top lowest-ping paths of the server that have no fresh result (force: all of them).
func (a *Agent) measureSpeeds(ctx context.Context, force bool) {
	n := a.cfg.Client.SpeedTop
	if n <= 0 {
		return
	}
	a.mu.Lock()
	list := paths.SpeedCandidates(a.group.Paths, a.pingCopy(), a.speedsCopy(), n, time.Now().UnixMilli(), force)
	a.mu.Unlock()
	for _, p := range list {
		if ctx.Err() != nil {
			return
		}
		net := a.netFn()
		a.mu.Lock()
		stored := a.st.Edges.Stored(net, p.ID)
		a.mu.Unlock()
		res, ok := a.speedOnce(ctx, p, stored)
		if !ok || res.DownMbit <= 0 {
			a.log.Info("speed test failed", "path", p.Name, "err", res.Err)
			continue
		}
		a.mu.Lock()
		a.st.Speed[p.ID] = paths.Speed{Down: res.DownMbit, Up: res.UpMbit, Ms: int(res.ConnectMs), At: time.Now().UnixMilli()}
		a.saveLocked()
		a.mu.Unlock()
		a.log.Info("speed test", "path", p.Name, "down_mbit", res.DownMbit, "up_mbit", res.UpMbit)
	}
}

// measureLoop pings and speed-tests soon after start (once the tunnel had a moment to come up) and then every few hours.
func (a *Agent) measureLoop(ctx context.Context) {
	first := true
	for {
		d := measureEvery
		if first {
			d, first = 30*time.Second, false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(d):
		}
		a.measurePings(ctx)
		a.measureSpeeds(ctx, false)
	}
}
