package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"hstun/internal/client"
)

// speedBudget bounds a whole SpeedTest call: the session setup plus both directions (each at most speedWindow).
const (
	speedBudget = 20 * time.Second
	speedBytes  = 4 << 20
)

var speedWindow = 6 * time.Second

var (
	speedMu   sync.Mutex
	speedRuns = map[int]context.CancelFunc{}
	speedNext int
)

// SpeedCancel stops the speed tests that are running (each returns {"error":"context canceled"}). It is safe to call
// when none is running.
func SpeedCancel() {
	speedMu.Lock()
	defer speedMu.Unlock()
	for _, c := range speedRuns {
		c()
	}
}

// SpeedTest measures the bandwidth to the profile's exit from this device, without a running tunnel (a running one
// is not touched, but shares the link). It opens its own session, downloads and uploads over the exit's probe
// streams (the same ones Probe uses), each direction stopping at 4 MB or after 6 s, and times only the steady part
// (after the first chunk), not the handshake. It returns JSON {"down_mbit", "up_mbit", "ms" (session setup time),
// "carrier", "ok": true} or {"error"}; the whole call is limited to about 20 s and SpeedCancel ends it early. With
// carrier "auto" it tries ws, http, chunk in turn until one connects. An exit older than 0.5.0 (or with probes off)
// cannot be tested.
func SpeedTest(profileJSON string, prot Protector) string {
	cfg, p, err := buildConfig(profileJSON)
	if err != nil {
		return errJSON(err)
	}
	control, resolver := dialHooks(p, prot)
	ctx, cancel := context.WithTimeout(context.Background(), speedBudget)
	defer cancel()
	speedMu.Lock()
	speedNext++
	id := speedNext
	speedRuns[id] = cancel
	speedMu.Unlock()
	defer func() {
		speedMu.Lock()
		delete(speedRuns, id)
		speedMu.Unlock()
	}()

	carriers := []string{cfg.Client.Carrier}
	if cfg.Client.Carrier == "auto" {
		carriers = []string{"ws", "http", "chunk"}
	}
	var res client.SpeedResult
	for _, c := range carriers {
		res = client.SpeedTest(ctx, cfg, logger(), client.SpeedOptions{
			Carrier: c, Bytes: speedBytes, Window: speedWindow, Control: control, Resolver: resolver,
		})
		if res.Err == "" || ctx.Err() != nil || res.ConnectMs > 0 {
			break // worked, cancelled, or connected and failed later (another carrier would not help)
		}
	}
	if res.Err != "" {
		return errJSON(errors.New(res.Err))
	}
	b, _ := json.Marshal(map[string]any{
		"ok": true, "down_mbit": res.DownMbit, "up_mbit": res.UpMbit, "ms": res.ConnectMs, "carrier": res.Carrier,
	})
	return string(b)
}
