package client

import "testing"

func TestCallsRating(t *testing.T) {
	good := UDPProbe{Supported: true, ExitUDP: "on", Sent: 100, P50Ms: 80, P95Ms: 120, JitterMs: 5}
	for _, c := range []struct {
		name    string
		mod     func(*UDPProbe)
		carrier string
		want    string
	}{
		{"clean", func(*UDPProbe) {}, "ws", "ok"},
		{"http", func(*UDPProbe) {}, "http", "ok"},
		{"chunk", func(*UDPProbe) {}, "chunk", "no"},
		{"old exit", func(u *UDPProbe) { u.Supported = false }, "ws", "no"},
		{"udp dns", func(u *UDPProbe) { u.ExitUDP = "dns" }, "ws", "no"},
		{"all lost", func(u *UDPProbe) { u.Lost = 100; u.LossPct = 100 }, "ws", "no"},
		{"3% loss", func(u *UDPProbe) { u.Lost = 3; u.LossPct = 3 }, "ws", "poor"},
		{"slow", func(u *UDPProbe) { u.P95Ms = 450 }, "ws", "poor"},
		{"jittery", func(u *UDPProbe) { u.JitterMs = 45 }, "ws", "poor"},
		{"very slow", func(u *UDPProbe) { u.P95Ms = 900 }, "ws", "no"},
		{"8% loss", func(u *UDPProbe) { u.Lost = 8; u.LossPct = 8 }, "ws", "no"},
	} {
		u := good
		c.mod(&u)
		if got, why := callsRating(&u, c.carrier); got != c.want {
			t.Errorf("%s: %s (%s), want %s", c.name, got, why, c.want)
		}
	}
}
