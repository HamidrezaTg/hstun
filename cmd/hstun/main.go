// hstun carries TCP over an ordinary HTTPS connection (WebSocket or HTTP
// request/response) with an authenticated handshake and stream multiplexing.
// `server` listens for carrier connections, `client` dials them; each can act
// as the entry (user-facing ports) or the exit (targets), so both reverse mode
// (the restricted side listens) and direct mode (the restricted side dials) are supported.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hstun/internal/agent"
	"hstun/internal/auth"
	"hstun/internal/client"
	"hstun/internal/config"
	hsubcli "hstun/internal/hsub/cli"
	"hstun/internal/server"
)

var version = "0.12.5"

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  hstun keygen -out FILE        write a new 32-byte secret (0600), print only its key id
  hstun check  -config FILE     validate a server or client config (-mode server|client)
  hstun server -config FILE     run the tunnel server (listening side)
  hstun client -config FILE     run the tunnel client (dialing side)
  hstun sub    -config FILE show|refresh|paths|edges|scan   the agent of a client with subscription = "...": servers, active path, edges, reports
  hstun probe  -config FILE     measure the path to the exit (carrier, fingerprint, sizes, soak, UDP for calls, speed)
  hstun edges  -config FILE [ADDR|CIDR|A.B.C.D-N ...]
                                rank edge IPs for connect: TLS handshakes with the config's name, loss and time; changes nothing
  hstun cfprobe [flags]         measure how the path cuts connections to a Cloudflare-fronted exit (hstun cfprobe -h; report FILE summarises)
  hstun userkey -master FILE    make one per-user key (-expires 30d|2027-01-31, -mbit N); prints it: keep the output private
  hstun pair-info [-json] [CODE|LINE ...]
                                show what a pair code or hstun:// line carries (server, carrier, paths, TLS, user id, expiry) without any secret
  hstun decoy  -out DIR          write a generated decoy website (-kind blog|docs|portfolio|smallbiz, -seed S, -domain D, -replace)
  hstun usage -config server.toml [-user NAME] [-json|-tsv]   (per-user byte counters of an exit)
  hstun panel ...               the panel for hstun exits: nodes, inbounds, users with quotas, the web page, the subscription server (hstun panel help)
  hstun node-agent ...          the agent that runs on every host with exits and serves the panel (hstun node-agent help)
  hstun version
`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "keygen":
		keygen(os.Args[2:])
	case "check":
		check(os.Args[2:])
	case "server":
		runServer(os.Args[2:])
	case "client":
		runClient(os.Args[2:])
	case "sub":
		runSub(os.Args[2:])
	case "probe":
		runProbe(os.Args[2:])
	case "edges":
		runEdges(os.Args[2:])
	case "cfprobe":
		runCFProbe(os.Args[2:])
	case "userkey":
		userkey(os.Args[2:])
	case "pair-info":
		runPairInfo(os.Args[2:])
	case "decoy":
		runDecoy(os.Args[2:])
	case "usage":
		runUsage(os.Args[2:])
	case "panel":
		hsubcli.Version = version
		if err := hsubcli.RunPanel(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err)
		}
	case "node-agent":
		hsubcli.Version = version
		if err := hsubcli.RunNodeAgent(os.Args[2:], os.Stdout); err != nil {
			fatal(err)
		}
	case "version":
		fmt.Println("hstun", version)
	default:
		usage()
	}
}

func logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "hstun:", err)
	os.Exit(1)
}

func keygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "", "file to create (must not exist)")
	_ = fs.Parse(args)
	if *out == "" {
		fatal(fmt.Errorf("keygen needs -out"))
	}
	k, err := auth.Generate()
	if err != nil {
		fatal(err)
	}
	if err := auth.WriteKeyFile(*out, k); err != nil {
		fatal(err)
	}
	// The key is never printed; the id only helps to tell keys apart.
	fmt.Printf("wrote %s (key id %02x)\n", *out, auth.KeyID(k))
}

// userkey derives one user's key from the exit's user master (hstun-ctl user add calls it).
func userkey(args []string) {
	fs := flag.NewFlagSet("userkey", flag.ExitOnError)
	master := fs.String("master", "", "the exit's user master key file")
	expires := fs.String("expires", "", "how long the key works: a duration such as 30d or 720h, or a date YYYY-MM-DD (UTC); empty = no expiry")
	mbit := fs.Uint("mbit", 0, "speed limit for this user in Mbit/s each way (0 = the exit's max_mbit_per_key)")
	id := fs.String("id", "", "derive the key of an EXISTING user again (12 hex characters from users.tsv); -expires then takes the stored value (RFC 3339 or never)")
	_ = fs.Parse(args)
	if *master == "" {
		fatal(fmt.Errorf("userkey needs -master"))
	}
	m, err := auth.LoadKeyFile(*master)
	if err != nil {
		fatal(err)
	}
	if *mbit > 65535 {
		fatal(fmt.Errorf("-mbit must be 0..65535"))
	}
	var until time.Time
	if *id != "" {
		t, err := existingToken(*id, *expires, uint16(*mbit))
		if err != nil {
			fatal(err)
		}
		printUserKey(m, t, *mbit)
		return
	}
	if *expires != "" {
		if until, err = parseExpiry(*expires, time.Now()); err != nil {
			fatal(err)
		}
	}
	t, err := auth.NewUserToken(until, uint16(*mbit))
	if err != nil {
		fatal(err)
	}
	printUserKey(m, t, *mbit)
}

func printUserKey(m []byte, t auth.UserToken, mbit uint) {
	exp := "never"
	if t.Expires != 0 {
		exp = time.Unix(int64(t.Expires), 0).UTC().Format(time.RFC3339)
	}
	fmt.Printf("id=%s\ntoken=%s\nsecret=%s\nexpires=%s\nmbit=%d\nhello_key=%s\n", t.IDHex(), t.Hex(), hex.EncodeToString(auth.UserKey(m, t)), exp, mbit, hex.EncodeToString(auth.UserHelloKey(m)))
}

// existingToken rebuilds the token of a user that was added earlier from the values users.tsv keeps
// (id, expiry as RFC 3339 or "never", mbit): the key is a pure function of master and token, so
// printing the lines again never creates a new key.
func existingToken(id, expires string, mbit uint16) (auth.UserToken, error) {
	var t auth.UserToken
	b, err := hex.DecodeString(id)
	if err != nil || len(b) != len(t.ID) {
		return t, fmt.Errorf("-id must be %d hex characters", 2*len(t.ID))
	}
	copy(t.ID[:], b)
	t.Mbit = mbit
	if expires != "" && expires != "never" {
		e, err := time.Parse(time.RFC3339, expires)
		if err != nil || e.Unix() <= 0 || e.Unix() > 1<<32-1 {
			return t, fmt.Errorf("-expires %q: with -id use never or the RFC 3339 time users.tsv stores", expires)
		}
		t.Expires = uint32(e.Unix())
	}
	return t, nil
}

// parseExpiry reads "30d", any Go duration ("720h") or a UTC date (the key ends at the start of that day).
func parseExpiry(s string, now time.Time) (time.Time, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		var n int
		if _, err := fmt.Sscanf(d, "%d", &n); err == nil && n > 0 && fmt.Sprint(n) == d {
			return now.Add(time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if dur, err := time.ParseDuration(s); err == nil && dur > 0 {
		return now.Add(dur), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil && t.After(now) {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("-expires %q: use 30d, 720h or a future date YYYY-MM-DD", s)
}

func check(args []string) {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	path := fs.String("config", "", "config file")
	mode := fs.String("mode", "", "server or client (default: guessed from the file)")
	_ = fs.Parse(args)
	if *path == "" {
		fatal(fmt.Errorf("check needs -config"))
	}
	if *mode == "" {
		if _, err := config.LoadServer(*path); err == nil {
			*mode = "server"
		} else {
			*mode = "client"
		}
	}
	switch *mode {
	case "server":
		cfg, err := config.LoadServer(*path)
		if err != nil {
			fatal(err)
		}
		if _, err := server.New(cfg, logger()); err != nil {
			fatal(err)
		}
		fmt.Println("server config ok:", cfg.Server.Listen, "role", cfg.Server.Role, "carriers", cfg.Server.Carriers)
	case "client":
		cfg, err := config.LoadClient(*path)
		if err != nil {
			fatal(err)
		}
		if cfg.Client.Subscription != "" { // the agent builds a client per path; check the front and the state directory instead
			if _, err := client.NewFront(cfg, logger()); err != nil {
				fatal(err)
			}
			fmt.Println("client config ok: subscription (agent), role", cfg.Client.Role, "state", orState(cfg))
			return
		}
		if _, err := client.New(cfg, logger()); err != nil {
			fatal(err)
		}
		fmt.Println("client config ok:", cfg.Client.Server, "role", cfg.Client.Role, "carrier", cfg.Client.Carrier)
	default:
		fatal(fmt.Errorf("-mode must be server or client"))
	}
}

// stopContext is cancelled by the first SIGINT or SIGTERM, which starts a
// graceful stop (streams in flight get drain_timeout to finish). It then gives
// the signals back to the runtime, so a second one ends the process at once.
func stopContext() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() { <-ctx.Done(); stop() }()
	return ctx
}

func runServer(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	path := fs.String("config", "", "server config file")
	_ = fs.Parse(args)
	if *path == "" {
		fatal(fmt.Errorf("server needs -config"))
	}
	cfg, err := config.LoadServer(*path)
	if err != nil {
		fatal(err)
	}
	log := logger()
	s, err := server.New(cfg, log)
	if err != nil {
		fatal(err)
	}
	if err := s.Listen(); err != nil {
		fatal(err)
	}
	ctx := stopContext()
	if err := s.Serve(ctx); err != nil {
		fatal(err)
	}
}

func runClient(args []string) {
	fs := flag.NewFlagSet("client", flag.ExitOnError)
	path := fs.String("config", "", "client config file")
	_ = fs.Parse(args)
	if *path == "" {
		fatal(fmt.Errorf("client needs -config"))
	}
	cfg, err := config.LoadClient(*path)
	if err != nil {
		fatal(err)
	}
	if cfg.Client.Subscription != "" {
		a, err := agent.New(cfg, logger(), version)
		if err != nil {
			fatal(err)
		}
		if err := a.Listen(); err != nil {
			fatal(err)
		}
		runMain(func(ctx context.Context) {
			if err := a.Run(ctx); err != nil {
				fatal(err)
			}
		})
		return
	}
	c, err := client.New(cfg, logger())
	if err != nil {
		fatal(err)
	}
	if err := c.Listen(); err != nil {
		fatal(err)
	}
	runMain(c.Run)
}

func orState(cfg *config.ClientFile) string {
	if cfg.Client.StateDir != "" {
		return cfg.Client.StateDir
	}
	return agent.DefaultStateDir()
}

// runProbe dials one carrier session with the chosen carrier and TLS fingerprint and
// measures it: escalating echo sizes, an idle gap, a soak, bulk speed each way.
// The exit must be 0.5.0 or later with probes on; an older exit only gets the
// handshake and forward-stream check. Prints one JSON object with -json.
func runProbe(args []string) {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	path := fs.String("config", "", "client config file (an entry)")
	car := fs.String("carrier", "", "ws, http or chunk (default: the config's carrier; auto means ws)")
	fp := fs.String("fingerprint", "", "tls_fingerprint to use (default: the config's)")
	frag := fs.String("fragment", "", "tls_fragment to use (default: the config's)")
	soak := fs.Duration("soak", 20*time.Second, "one small echo per second for this long (0 = skip)")
	idle := fs.Duration("idle", 10*time.Second, "quiet time before one more echo (0 = skip)")
	bulk := fs.Int("bulk", 4<<20, "bytes moved each way for the speed figure (0 = skip)")
	udp := fs.Duration("udp", 5*time.Second, "voice-like UDP echo (50 datagrams/s) for this long, rated for calls (0 = skip)")
	budget := fs.Int("budget", 0, "packet-budget probe: this many small client writes, each answered, then a 128 KB pull, run first (0 = skip; 60 shows a path that cuts a flow after 20-35 client packets)")
	asJSON := fs.Bool("json", false, "print one JSON object")
	_ = fs.Parse(args)
	if *path == "" {
		fatal(fmt.Errorf("probe needs -config"))
	}
	cfg, err := config.LoadClient(*path)
	if err != nil {
		fatal(err)
	}
	carrierName := *car
	if carrierName == "" {
		carrierName = cfg.Client.Carrier
	}
	if carrierName == "auto" {
		carrierName = "ws"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res := client.Probe(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), client.ProbeOptions{
		Carrier: carrierName, Fingerprint: *fp, Fragment: *frag,
		Idle: *idle, Soak: *soak, BulkDown: *bulk, BulkUp: *bulk, UDP: *udp, Budget: *budget,
	})
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(res)
	} else {
		printProbe(res)
	}
	if res.Verdict != "ok" {
		os.Exit(1)
	}
}

// runEdges tests candidate addresses for `connect` from this host: a few TLS
// handshakes each with the config's server name, fingerprint and certificate
// check, then a ranked list and a suggested connect line. It changes nothing.
func runEdges(args []string) {
	fs := flag.NewFlagSet("edges", flag.ExitOnError)
	path := fs.String("config", "", "client config file (an entry)")
	tries := fs.Int("tries", 4, "handshakes per address")
	timeout := fs.Duration("timeout", 3*time.Second, "time allowed for one dial plus TLS handshake")
	top := fs.Int("top", 3, "how many addresses to suggest")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)
	if *path == "" {
		fatal(fmt.Errorf("edges needs -config"))
	}
	if *tries < 1 || *tries > 20 {
		fatal(fmt.Errorf("-tries must be 1..20"))
	}
	cfg, err := config.LoadClient(*path)
	if err != nil {
		fatal(err)
	}
	_, port, err := net.SplitHostPort(cfg.Client.Server)
	if err != nil {
		fatal(err)
	}
	targets := append([]string(nil), cfg.Client.Connect...)
	if fs.NArg() > 0 {
		targets = append(targets, fs.Args()...)
	} else {
		targets = append(targets, client.DefaultEdgeCandidates...)
	}
	addrs, err := client.ExpandTargets(targets, port)
	if err != nil {
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !*asJSON {
		fmt.Fprintf(os.Stderr, "testing %d addresses, %d TLS handshakes each (server name %s)...\n", len(addrs), *tries, sniOf(cfg))
	}
	res, err := client.ScanEdges(ctx, cfg, addrs, *tries, *timeout)
	if err != nil {
		fatal(err)
	}
	best := client.Suggest(res, *top)
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"results": res, "suggest": best})
		return
	}
	inUse := map[string]bool{}
	for _, a := range cfg.Client.Connect {
		inUse[a] = true
	}
	fmt.Printf("%-24s %6s %10s  %s\n", "address", "loss", "handshake", "")
	for _, r := range res {
		note := r.Err
		if inUse[r.Addr] {
			note = strings.TrimSpace("(in connect now) " + note)
		}
		ms := "-"
		if r.OK > 0 {
			ms = fmt.Sprintf("%.0f ms", r.Median)
		}
		fmt.Printf("%-24s %5.0f%% %10s  %s\n", r.Addr, 100*r.Loss, ms, note)
	}
	if len(best) == 0 {
		fmt.Println("\nno address completed a handshake: the name may be blocked, or none of these addresses serve it")
		os.Exit(1)
	}
	q := make([]string, len(best))
	for i, a := range best {
		q[i] = strconv.Quote(a)
	}
	fmt.Printf("\nsuggested (nothing was changed):\n  connect = [%s]\n", strings.Join(q, ", "))
}

func sniOf(cfg *config.ClientFile) string {
	if cfg.Client.SNI != "" {
		return cfg.Client.SNI
	}
	h, _, _ := net.SplitHostPort(cfg.Client.Server)
	return h
}

func printProbe(r client.ProbeResult) {
	fmt.Printf("carrier %s, fingerprint %s, fragment %s: %s (%.0f s)\n", r.Carrier, r.Fingerprint, r.Fragment, r.Verdict, r.Seconds)
	if !r.Connected {
		fmt.Println("  no session:", r.Error)
		return
	}
	fmt.Printf("  session up in %.0f ms\n", r.ConnectMs)
	if !r.ExitProbe {
		fmt.Printf("  the exit does not answer probe streams (older than 0.5.0, or disable_probe); forward stream opens: %v\n", r.ForwardOK)
		return
	}
	if b := r.Budget; b != nil {
		if b.OK {
			fmt.Printf("  packet budget: %d writes answered, %d bytes pulled: ok\n", b.Echoed, b.Pulled)
		} else {
			fmt.Printf("  packet budget: FAIL after %d of %d writes, %d of %d bytes pulled (%s): the path cuts a flow after a packet budget\n", b.Echoed, b.Writes, b.Pulled, b.Want, b.Err)
		}
	}
	for _, s := range r.Steps {
		if s.OK {
			fmt.Printf("  echo %7d bytes ok   %7.0f ms\n", s.Bytes, s.Ms)
		} else {
			fmt.Printf("  echo %7d bytes FAIL %s\n", s.Bytes, s.Err)
		}
	}
	if r.IdleOK != nil {
		fmt.Printf("  after the idle gap: %v\n", *r.IdleOK)
	}
	if r.SoakSent > 0 {
		fmt.Printf("  soak: %d sent, %d lost, median %.0f ms\n", r.SoakSent, r.SoakLost, r.SoakP50Ms)
	}
	if u := r.UDP; u != nil {
		switch {
		case !u.Supported:
			fmt.Println("  udp: not supported (the exit is older than 0.8, or has probes off); calls: no")
		case u.Sent > 0:
			fmt.Printf("  udp: %d sent, %.1f%% lost, round trip p50 %.0f ms p95 %.0f ms, jitter %.0f ms (exit udp = %s)\n",
				u.Sent, u.LossPct, u.P50Ms, u.P95Ms, u.JitterMs, u.ExitUDP)
			fallthrough
		default:
			if u.Why != "" {
				fmt.Printf("  calls: %s (%s)\n", u.Calls, u.Why)
			} else {
				fmt.Printf("  calls: %s\n", u.Calls)
			}
		}
	}
	if r.DownMbit > 0 || r.UpMbit > 0 {
		fmt.Printf("  speed: down %.1f Mbit/s, up %.1f Mbit/s\n", r.DownMbit, r.UpMbit)
	}
}
