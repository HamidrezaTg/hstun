package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"syscall"
	"time"

	"hstun/internal/config"
)

// RaceOptions are the options of RaceProbe.
type RaceOptions struct {
	Carrier string // ws, http or chunk
	// Echo bounds the soak echo (0 = 8 s).
	Echo time.Duration
	// Control and Resolver are passed to SetDialer.
	Control  func(network, address string, rc syscall.RawConn) error
	Resolver *net.Resolver
}

// RaceResult is what RaceProbe measured: ConnectMs is the carrier handshake plus the session set-up, SoakMs the echo through it.
type RaceResult struct {
	Carrier   string
	ConnectMs float64
	SoakMs    float64
	Err       string
}

// OK says the path connected and carried the echo.
func (r RaceResult) OK() bool { return r.Err == "" }

// errProbeRefused is what openProbe returns when the exit answers the probe stream with a refusal.
var errProbeRefused = errors.New("exit refused the probe stream")

// RaceProbe is one racer of the agent's connect: it dials one carrier session of cfg, passes one small echo through it and closes
// everything again (the session is not added to any hub, so no user traffic can reach it). It returns as soon as the session is
// closed, also when ctx is cancelled (a racer that lost). An exit that refuses probe streams (older than 0.5.0, or probes off) still
// counts as passed: the refusal came back through the session, which proves the round trip.
func RaceProbe(ctx context.Context, cfg *config.ClientFile, log *slog.Logger, ro RaceOptions) (res RaceResult) {
	res.Carrier = ro.Carrier
	c2 := *cfg
	c2.Client.Carrier = ro.Carrier
	c2.Client.AutoOrder = nil
	c, err := New(&c2, log)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	c.SetDialer(ro.Control, ro.Resolver)
	t0 := time.Now()
	ms, done, err := openSpeedSession(ctx, c, SpeedOptions{Carrier: ro.Carrier})
	if err != nil {
		res.Err = ctxErr(ctx, "", err)
		return res
	}
	defer done()
	res.ConnectMs = float64(time.Since(t0).Microseconds()) / 1000
	echo := ro.Echo
	if echo <= 0 {
		echo = 8 * time.Second
	}
	t1 := time.Now()
	st, err := openProbe(ms, "echo")
	switch {
	case errors.Is(err, errProbeRefused):
		res.SoakMs = float64(time.Since(t1).Microseconds()) / 1000
		return res
	case err != nil:
		res.Err = ctxErr(ctx, "echo: ", err)
		return res
	}
	defer st.Close()
	want := make([]byte, 64)
	_, _ = rand.Read(want)
	_ = st.SetDeadline(time.Now().Add(echo))
	if _, err := st.Write(want); err != nil {
		res.Err = ctxErr(ctx, "echo: ", err)
		return res
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(st, got); err != nil || !bytes.Equal(got, want) {
		if err == nil {
			err = errors.New("the echo differs")
		}
		res.Err = ctxErr(ctx, "echo: ", err)
		return res
	}
	res.SoakMs = float64(time.Since(t1).Microseconds()) / 1000
	return res
}
