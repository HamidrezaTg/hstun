package client

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"

	"hstun/internal/config"
	"hstun/internal/mux"
	"hstun/internal/proto"
)

// SpeedOptions bound a speed test: each direction stops at Bytes or after Window, whichever comes first.
type SpeedOptions struct {
	Carrier  string        // ws, http or chunk
	Bytes    int           // per direction (0 = 4 MB)
	Window   time.Duration // per direction (0 = 6 s)
	Control  func(network, address string, rc syscall.RawConn) error
	Resolver *net.Resolver
}

// SpeedResult is the outcome of SpeedTest.
type SpeedResult struct {
	Carrier   string
	ConnectMs float64 // dial plus session handshake
	DownMbit  float64
	UpMbit    float64
	Err       string
}

// speedFirst is the part of each transfer that is not counted: the first chunk pays for the stream's first round trip.
const speedFirst = 32 << 10

// SpeedTest opens its own session to the exit, downloads and uploads over KindProbe streams and returns the
// steady-state rates. The timer of a direction starts after its first chunk, so stream setup is not in the figure.
func SpeedTest(ctx context.Context, cfg *config.ClientFile, log *slog.Logger, so SpeedOptions) (res SpeedResult) {
	if so.Bytes <= 0 {
		so.Bytes = 4 << 20
	}
	if so.Window <= 0 {
		so.Window = 6 * time.Second
	}
	res.Carrier = so.Carrier
	c2 := *cfg
	c2.Client.Carrier = so.Carrier
	c2.Client.AutoOrder = nil
	c, err := New(&c2, log)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	c.SetDialer(so.Control, so.Resolver)
	t0 := time.Now()
	conn, err := c.dialCarrier(ctx, so.Carrier)
	if err != nil {
		res.Err = "connect: " + err.Error()
		return res
	}
	defer conn.Close()
	var mopts []mux.Option
	if carrierID(so.Carrier) == proto.CarrierHTTP {
		mopts = append(mopts, mux.SlowCarrier())
	}
	ms, err := mux.Dialer(conn, c.ping, mopts...)
	if err != nil {
		res.Err = "mux: " + err.Error()
		return res
	}
	defer ms.Close()
	res.ConnectMs = float64(time.Since(t0).Microseconds()) / 1000
	go mux.Refuse(ms, func(p string) {
		if proto.HasCap(p, proto.CapPadding) {
			conn.SetPeerPadding(true)
		}
	})
	mux.Announce(ms)
	// a cancelled test ends the session, which unblocks every read and write below
	stop := context.AfterFunc(ctx, func() { _ = ms.Close() })
	defer stop()

	down, err := speedDown(ms, so)
	if err != nil {
		res.Err = ctxErr(ctx, "download: ", err)
		return res
	}
	res.DownMbit = down
	up, err := speedUp(ms, so)
	if err != nil {
		res.Err = ctxErr(ctx, "upload: ", err)
		return res
	}
	res.UpMbit = up
	return res
}

func ctxErr(ctx context.Context, prefix string, err error) string {
	if ctx.Err() != nil {
		return ctx.Err().Error()
	}
	return prefix + err.Error()
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func mbit(n int, d time.Duration) float64 {
	if d <= 0 {
		d = time.Microsecond
	}
	return float64(n) * 8 / 1e6 / d.Seconds()
}

// speedDown reads a "source" stream until Bytes or the window; the data after the first chunk is what is timed.
func speedDown(ms *yamux.Session, so SpeedOptions) (float64, error) {
	st, err := openProbe(ms, "source:"+strconv.Itoa(so.Bytes))
	if err != nil {
		return 0, err
	}
	defer st.Reset()                                                   // the exit stops writing when the stream is reset (a no-op after a complete read)
	_ = st.SetReadDeadline(time.Now().Add(so.Window + 10*time.Second)) // a stalled first chunk
	buf := make([]byte, 32<<10)
	got := 0
	var t1 time.Time
	counted := 0
	for got < so.Bytes {
		n, err := st.Read(buf)
		got += n
		if t1.IsZero() && got >= speedFirst {
			t1 = time.Now()
			counted = got
			_ = st.SetReadDeadline(t1.Add(so.Window))
		}
		if err != nil {
			if isTimeout(err) && !t1.IsZero() {
				break
			}
			if err == io.EOF && got >= so.Bytes {
				break
			}
			return 0, err
		}
	}
	if t1.IsZero() {
		return 0, fmt.Errorf("only %d bytes came", got)
	}
	return mbit(got-counted, time.Since(t1)), nil
}

// speedUp writes to a "sink" stream until Bytes or the window, then waits for the exit's byte count, so the rate
// is what arrived, not what sat in a buffer.
func speedUp(ms *yamux.Session, so SpeedOptions) (float64, error) {
	st, err := openProbe(ms, "sink")
	if err != nil {
		return 0, err
	}
	defer st.Reset()
	_ = st.SetDeadline(time.Now().Add(so.Window + 20*time.Second))
	chunk := make([]byte, 32<<10)
	sent := 0
	var t1 time.Time
	counted := 0
	for sent < so.Bytes && (t1.IsZero() || time.Since(t1) < so.Window) {
		k := min(len(chunk), so.Bytes-sent)
		if _, err := st.Write(chunk[:k]); err != nil {
			return 0, err
		}
		sent += k
		if t1.IsZero() && sent >= speedFirst {
			t1 = time.Now()
			counted = sent
		}
	}
	if t1.IsZero() {
		return 0, fmt.Errorf("only %d bytes went", sent)
	}
	if err := st.Close(); err != nil { // FIN: the exit answers with the count
		return 0, err
	}
	var b [8]byte
	if _, err := io.ReadFull(st, b[:]); err != nil || int(binary.BigEndian.Uint64(b[:])) != sent {
		return 0, fmt.Errorf("the exit counted %d of %d bytes: %v", binary.BigEndian.Uint64(b[:]), sent, err)
	}
	return mbit(sent-counted, time.Since(t1)), nil
}
