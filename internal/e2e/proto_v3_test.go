package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"hstun/internal/auth"
	"hstun/internal/carrier"
	"hstun/internal/carrier/ws"
	"hstun/internal/client"
	"hstun/internal/config"
	"hstun/internal/proto"
	"hstun/internal/testutil"
)

func sessionProtos(e *env) []int {
	var out []int
	for _, s := range e.srv.SessionList() {
		out = append(out, s.Proto)
	}
	return out
}

func allProto(e *env, want int) bool {
	ps := sessionProtos(e)
	if len(ps) == 0 {
		return false
	}
	for _, p := range ps {
		if p != want {
			return false
		}
	}
	return true
}

// Every carrier sets up protocol 3 with a current exit and moves data.
func TestV3OnEveryCarrier(t *testing.T) {
	for _, tc := range []struct {
		name, carrier string
		h2            bool
		mut           func(*config.ClientSection)
	}{
		{"ws", "ws", false, nil},
		{"http", "http", false, nil},
		{"chunk reuse", "chunk", false, nil},
		{"chunk no reuse", "chunk", false, func(c *config.ClientSection) { c.ChunkReuse = "off" }},
		{"http over h2 front", "http", true, nil},
		{"chunk over h2 front", "chunk", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startServer(t, []string{"ws", "http"})
			addr, ca := e.tunnel, e.certPath
			if tc.h2 {
				f := testutil.NewH2Front(t, e.tunnel)
				addr, ca = f.Addr, f.Cert
			}
			e.startClientWith(t, tc.carrier, addr, ca, tc.mut)
			if !allProto(e, 3) {
				t.Fatalf("sessions %v, want protocol 3", sessionProtos(e))
			}
			if err := roundTrip(e.fwd, 512<<10); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// max_protocol = 2 makes a client speak v2 to a current exit, which still accepts it.
func TestV2ClientToV3Exit(t *testing.T) {
	for _, c := range []string{"ws", "http", "chunk"} {
		e := startServer(t, []string{"ws", "http"})
		e.startClientWith(t, c, e.tunnel, e.certPath, func(s *config.ClientSection) { s.MaxProtocol = 2 })
		if !allProto(e, 2) {
			t.Fatalf("%s: sessions %v, want protocol 2", c, sessionProtos(e))
		}
		if err := roundTrip(e.fwd, 128<<10); err != nil {
			t.Fatalf("%s: %v", c, err)
		}
	}
}

// An exit with min_protocol = 3 refuses a v2 client (the client sees what it sees for a missing path)
// and takes a v3 one.
func TestMinProtocol3RefusesV2(t *testing.T) {
	for _, c := range []string{"ws", "http"} {
		e := startServerOpt(t, []string{"ws", "http"}, func(s *config.ServerFile) { s.Server.MinProtocol = 3 })
		e.startClientWith2(t, c, func(s *config.ClientSection) { s.MaxProtocol = 2 })
		time.Sleep(3 * time.Second) // the http carrier does not count refused hellos in handshake_fail
		if c == "ws" && e.srv.HandshakeFailures() < 1 {
			t.Fatal("ws: the refused v2 hello was not counted")
		}
		if e.srv.Sessions() != 0 {
			t.Fatalf("%s: a v2 client got a session from a min_protocol=3 exit", c)
		}
		e.startClientWith(t, c, e.tunnel, e.certPath, nil)
		if !allProto(e, 3) {
			t.Fatalf("%s: v3 client: %v", c, sessionProtos(e))
		}
	}
}

// startClientWith2 starts a client without waiting for a session.
func (e *env) startClientWith2(t *testing.T, carrierName string, mut func(*config.ClientSection)) *client.Client {
	t.Helper()
	cfg := config.DefaultClient()
	cfg.Client.Server, cfg.Client.Carrier, cfg.Client.Conns = e.tunnel, carrierName, 1
	cfg.Client.SecretFile, cfg.Client.Name, cfg.Client.WSPath, cfg.Client.HTTPPath = e.secret, "test", "/hs/ws", "/hs/h"
	cfg.Client.TLSVerify, cfg.Client.CAFile, cfg.Client.Ping, cfg.Client.IdleTimeout = "ca_file", e.certPath, "2s", "30s"
	cfg.Forward = []config.Forward{{Name: "x1", Target: e.echo}}
	if mut != nil {
		mut(&cfg.Client)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, e.log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return c
}

// A client with min_protocol = 3 against an exit that only does v2 never falls back. The exit is
// simulated by a server that treats every hello as a legacy one: a min_protocol=3 CLIENT meets it
// through the max_protocol knob of a second client config that cannot reach v3; here we only check
// the config contradiction is refused, the live fallback is covered by scripts/test-compat.sh.
func TestClientProtocolConfigContradiction(t *testing.T) {
	cfg := config.DefaultClient()
	cfg.Client.Server, cfg.Client.SecretFile = "127.0.0.1:1", "x"
	cfg.Client.MinProtocol, cfg.Client.MaxProtocol = 3, 2
	cfg.Forward = []config.Forward{{Name: "x1", Target: "127.0.0.1:1"}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "min_protocol") {
		t.Fatalf("got %v", err)
	}
}

// A device whose clock is hours off still gets protocol 3: after the first refusal it reads the
// exit's Date header and shifts its hellos.
func TestV3ClockSkewSelfCorrects(t *testing.T) {
	for _, c := range []string{"ws", "http"} {
		for _, off := range []time.Duration{3 * time.Hour, -26 * time.Hour} {
			e := startServer(t, []string{"ws", "http"})
			cl := e.startClientWith2(t, c, nil)
			cl.SetClockOffset(off)
			waitFor(t, 20*time.Second, func() bool { return e.srv.Sessions() >= 1 })
			if !allProto(e, 3) {
				t.Fatalf("%s off %v: sessions %v, want protocol 3", c, off, sessionProtos(e))
			}
		}
	}
}

// With min_protocol = 3 the same device does not fall back to v2 if it cannot correct (a window
// it is beyond is still corrected here, so use a client that is pinned to v3 and an exit window of 10 s).
func TestV3SmallWindowStillCorrects(t *testing.T) {
	e := startServerOpt(t, []string{"ws"}, func(s *config.ServerFile) { s.Server.HelloWindow = "10s" })
	cl := e.startClientWith2(t, "ws", func(s *config.ClientSection) { s.MinProtocol = 3 })
	cl.SetClockOffset(90 * time.Second)
	waitFor(t, 20*time.Second, func() bool { return e.srv.Sessions() >= 1 })
	if !allProto(e, 3) {
		t.Fatal("not v3")
	}
}

// ---- the oracle ----

func rawHTTP(t *testing.T, e *env, path string, body []byte) (int, http.Header, []byte) {
	t.Helper()
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true}}
	req, _ := http.NewRequest("POST", "https://"+e.tunnel+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	h := resp.Header.Clone()
	h.Del("Date")
	return resp.StatusCode, h, b
}

// On the http carrier a hello that does not verify under a key gets, byte for byte (headers and
// body, Date aside), what a path that does not exist gets: wrong key with the right key id (the old
// 1-byte oracle), unknown key id, replay, a skewed hello, a v2 hello to a min_protocol=3 exit, garbage.
func TestHTTPHelloOracleIsClosed(t *testing.T) {
	e := startServerOpt(t, []string{"ws", "http"}, func(s *config.ServerFile) { s.Server.MinProtocol = 3 })
	key, err := auth.LoadKeyFile(e.secret)
	if err != nil {
		t.Fatal(err)
	}
	refCode, refHdr, refBody := rawHTTP(t, e, "/hs/h/nope", []byte("x"))
	if refCode != 404 {
		t.Fatalf("reference %d", refCode)
	}
	bad, _ := auth.Generate()
	hello := func(k []byte, cfg proto.ClientConfig) []byte {
		_, h, err := proto.NewClientState(k, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	wrongKeyRightID := hello(bad, proto.ClientConfig{Name: "x"})
	wrongKeyRightID[6] = auth.KeyID(key)
	unknownID := hello(bad, proto.ClientConfig{Name: "x"})
	unknownID[6] ^= 0xff
	if auth.KeyID(key) == unknownID[6] {
		unknownID[6] ^= 1
	}
	skewed := hello(key, proto.ClientConfig{Name: "x", Now: func() time.Time { return time.Now().Add(time.Hour) }})
	v2 := hello(key, proto.ClientConfig{Name: "x", Version: proto.HelloV2})
	good := hello(key, proto.ClientConfig{Name: "x"})
	cases := map[string][]byte{
		"wrong key, right key id": wrongKeyRightID, "unknown key id": unknownID, "skewed clock": skewed,
		"v2 hello to a min_protocol=3 exit": v2, "garbage": bytes.Repeat([]byte{'A'}, 143), "empty-ish": {1},
	}
	check := func(name string, body []byte) {
		code, hdr, b := rawHTTP(t, e, "/hs/h/o", body)
		if code != refCode || !bytes.Equal(b, refBody) || !headersEqual(hdr, refHdr) {
			t.Errorf("%s: answered %d %v %q, a missing path answers %d %v", name, code, hdr, b, refCode, refHdr)
		}
	}
	for name, body := range cases {
		check(name, body)
	}
	// the genuine hello is answered (200 with the challenge), and its replay is not
	if code, _, b := rawHTTP(t, e, "/hs/h/o", good); code != 200 || len(b) != 96 {
		t.Fatalf("genuine v3 hello: %d, %d bytes", code, len(b))
	}
	check("replayed hello", good)
}

func headersEqual(a, b http.Header) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if strings.Join(v, ",") != strings.Join(b[k], ",") {
			return false
		}
	}
	return true
}

// On websocket a hello that does not verify ends exactly like one with an unknown key id (or garbage):
// no byte comes back, the exit closes after its random pause.
func TestWSHelloOracleIsClosed(t *testing.T) {
	e := startServer(t, []string{"ws", "http"})
	key, _ := auth.LoadKeyFile(e.secret)
	host := strings.Split(e.tunnel, ":")[0]
	tc, err := carrier.ClientTLS(host, "ca_file", e.certPath, "", false)
	if err != nil {
		t.Fatal(err)
	}
	dial := func(hello []byte) (answered bool, took time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := ws.Dial(ctx, carrier.Options{Server: e.tunnel, SNI: host, WSPath: "/hs/ws", TLS: tc})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(8 * time.Second))
		start := time.Now()
		if err := proto.WriteMsg(c, proto.MsgHello, hello); err != nil {
			t.Fatal(err)
		}
		_, _, err = proto.ReadMsg(c)
		return err == nil, time.Since(start)
	}
	bad, _ := auth.Generate()
	mk := func(k []byte, cfg proto.ClientConfig) []byte {
		_, h, _ := proto.NewClientState(k, cfg)
		return h
	}
	wrong := mk(bad, proto.ClientConfig{Name: "x"})
	wrong[6] = auth.KeyID(key)
	unknown := mk(bad, proto.ClientConfig{Name: "x"})
	unknown[6] = auth.KeyID(key) ^ 0x5a
	skewed := mk(key, proto.ClientConfig{Name: "x", Now: func() time.Time { return time.Now().Add(time.Hour) }})
	for name, h := range map[string][]byte{"wrong key, right id": wrong, "unknown id": unknown, "skewed": skewed, "garbage": bytes.Repeat([]byte{7}, 100)} {
		answered, took := dial(h)
		if answered {
			t.Errorf("%s: the exit answered", name)
		}
		if took < 400*time.Millisecond { // proto.RejectDelay is 0.5 s and up
			t.Errorf("%s: closed after %v, want the reject pause", name, took)
		}
	}
	if answered, _ := dial(mk(key, proto.ClientConfig{Name: "x"})); !answered {
		t.Fatal("a genuine hello was not answered")
	}
}

// Per-user keys over v3, with and without the master's hello key (the token sealed or in clear).
func TestV3PerUserKeys(t *testing.T) {
	e, m, _ := userEnv(t)
	for _, sealed := range []bool{false, true} {
		for _, c := range []string{"ws", "http"} {
			tok, _ := auth.NewUserToken(time.Now().Add(time.Hour), 0)
			cfg := config.DefaultClient()
			x := &cfg.Client
			x.Server, x.Carrier, x.Conns, x.Secret, x.UserToken = e.tunnel, c, 1, auth.UserKey(m, tok), tok.Hex()
			x.WSPath, x.HTTPPath, x.TLSVerify, x.CAFile, x.Ping, x.IdleTimeout = "/hs/ws", "/hs/h", "ca_file", e.certPath, "2s", "30s"
			if sealed {
				x.HelloKey = hexOf(auth.UserHelloKey(m))
			}
			cfg.Forward = []config.Forward{{Name: "x1", Target: e.echo}}
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			cc, err := client.New(cfg, e.log)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { cc.Run(ctx); close(done) }()
			waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() >= 1 })
			if !allProto(e, 3) {
				t.Fatalf("sealed=%v %s: %v", sealed, c, sessionProtos(e))
			}
			if err := roundTrip(e.fwd, 64<<10); err != nil {
				t.Fatal(err)
			}
			stop()
			<-done
			waitFor(t, 10*time.Second, func() bool { return e.srv.Sessions() == 0 })
		}
	}
}

func hexOf(b []byte) string { return hex.EncodeToString(b) }
