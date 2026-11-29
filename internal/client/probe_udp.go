package client

import (
	"context"
	"encoding/binary"
	"math"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/hashicorp/yamux"

	"hstun/internal/dgram"
	"hstun/internal/proto"
)

// UDPProbe is the datagram echo of `hstun probe`: voice-like traffic (50 datagrams
// a second of 160 bytes, as a call sends) through the tunnel to the exit, which
// sends each one back (proto.ProbeUDPEcho). It measures the tunnel, not the exit's
// own internet path, on the probe's session.
type UDPProbe struct {
	// Supported is false when the exit does not know the echo (older than 0.8, or probes off).
	Supported bool `json:"supported"`
	// ExitUDP is what the exit announced: off, dns, on (unknown when nothing was heard).
	ExitUDP  string  `json:"exit_udp"`
	Sent     int     `json:"sent,omitempty"`
	Lost     int     `json:"lost,omitempty"` // not back within udpProbeLate
	LossPct  float64 `json:"loss_pct"`
	P50Ms    float64 `json:"p50_ms,omitempty"`
	P95Ms    float64 `json:"p95_ms,omitempty"`
	JitterMs float64 `json:"jitter_ms,omitempty"` // mean change of the round trip between consecutive datagrams
	// Calls rates the path for calls: ok, poor or no (see callsRating).
	Calls string `json:"calls"`
	Why   string `json:"why,omitempty"`
}

const (
	udpProbePPS  = 50
	udpProbeSize = 160
	// udpProbeLate: a datagram back later than this counts as lost (a call has
	// played past it long ago).
	udpProbeLate = time.Second
)

func udpLevelName(l int) string {
	switch l {
	case proto.UDPAll:
		return "on"
	case proto.UDPDNS:
		return "dns"
	case proto.UDPNone:
		return "off"
	}
	return "unknown"
}

func udpProbe(ctx context.Context, ms *yamux.Session, d time.Duration, carrierName string, level int) *UDPProbe {
	r := &UDPProbe{ExitUDP: udpLevelName(level)}
	st, err := openProbe(ms, proto.ProbeUDPEcho)
	if err != nil {
		r.Calls, r.Why = "no", "udp: not supported (the exit is older than 0.8, or has probes off)"
		return r
	}
	r.Supported = true
	as := dgram.New(st, dgram.Options{})
	defer as.Close()
	n := max(1, int(d/(time.Second/udpProbePPS)))
	sentAt := make([]time.Time, n)
	rtt := make([]time.Duration, n) // 0 = not back (in time)
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			dg, err := as.Recv()
			if err != nil {
				return
			}
			if len(dg.Data) < 4 {
				continue
			}
			seq := int(binary.BigEndian.Uint32(dg.Data))
			mu.Lock()
			if seq < n && !sentAt[seq].IsZero() && rtt[seq] == 0 {
				if el := time.Since(sentAt[seq]); el <= udpProbeLate {
					rtt[seq] = max(el, time.Microsecond)
				}
			}
			mu.Unlock()
		}
	}()
	to := proto.UDPDest{IP: netip.AddrFrom4([4]byte{127, 0, 0, 1}), Port: 7} // a label only: the exit answers itself
	tick := time.NewTicker(time.Second / udpProbePPS)
	payload := make([]byte, udpProbeSize)
loop:
	for i := 0; i < n; i++ {
		select {
		case <-tick.C:
		case <-ctx.Done():
			break loop
		case <-as.Done():
			break loop
		}
		binary.BigEndian.PutUint32(payload, uint32(i))
		mu.Lock()
		sentAt[i] = time.Now()
		mu.Unlock()
		as.Send(dgram.Datagram{Addr: to, Data: append([]byte(nil), payload...)})
		r.Sent++
	}
	tick.Stop()
	select { // the last ones may still come back
	case <-time.After(udpProbeLate):
	case <-ctx.Done():
	case <-as.Done():
	}
	as.Close()
	<-done
	mu.Lock()
	var got []time.Duration
	var jit float64
	var prev time.Duration
	for i := 0; i < r.Sent; i++ {
		if rtt[i] == 0 {
			r.Lost++
			continue
		}
		if prev != 0 {
			jit += math.Abs(float64(rtt[i] - prev))
		}
		prev = rtt[i]
		got = append(got, rtt[i])
	}
	mu.Unlock()
	if r.Sent > 0 {
		r.LossPct = math.Round(1000*float64(r.Lost)/float64(r.Sent)) / 10
	}
	if len(got) > 0 {
		if len(got) > 1 {
			r.JitterMs = ms3(time.Duration(jit / float64(len(got)-1)))
		}
		sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
		r.P50Ms = ms3(got[len(got)/2])
		r.P95Ms = ms3(got[min(len(got)-1, len(got)*95/100)])
	}
	r.Calls, r.Why = callsRating(r, carrierName)
	return r
}

func ms3(d time.Duration) float64 { return math.Round(float64(d.Microseconds())) / 1000 }

// callsRating turns the echo into ok / poor / no for calls:
//
//	no    the exit has no echo or does not carry UDP to every port (udp != on), the
//	      carrier is chunk, nothing came back, or loss > 5 %, p95 > 600 ms or jitter > 60 ms
//	ok    loss <= 1 %, p95 round trip <= 300 ms, jitter <= 30 ms
//	poor  in between (calls connect but break up)
func callsRating(r *UDPProbe, carrierName string) (string, string) {
	switch {
	case !r.Supported:
		return "no", "udp: not supported"
	case carrierName == "chunk":
		return "no", "the chunk carrier is not for calls (a new connection per request)"
	case r.Sent == 0 || r.Lost == r.Sent:
		return "no", "no datagram came back"
	case r.ExitUDP != "on":
		return "no", "the exit has udp = " + r.ExitUDP + " (calls need udp = on)"
	case r.LossPct <= 1 && r.P95Ms <= 300 && r.JitterMs <= 30:
		return "ok", ""
	case r.LossPct <= 5 && r.P95Ms <= 600 && r.JitterMs <= 60:
		return "poor", "loss, delay or jitter high for calls"
	}
	return "no", "loss, delay or jitter too high for calls"
}
