package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"hstun/internal/auth"
	"hstun/internal/cfprobe"
	"hstun/internal/config"
)

const cfprobeUsage = `usage:
  hstun cfprobe [flags]            measure how the path cuts connections to a Cloudflare-fronted exit
                                   (the exit needs "cfprobe = true" in server.toml; see docs/cfprobe.md)
  hstun cfprobe report FILE        summarise a results file (-json, -tz-offset 3h30m)
flags (run -h for the full list): -config entry.toml | -server host:443 -http-path /x -key-file F,
  -exp A,B,C,D  -budget 50MB  -time-budget 25m  -out results.jsonl  -repeat 30m -duration 48h
`

func runCFProbe(args []string) {
	if len(args) > 0 && args[0] == "report" {
		cfprobeReport(args[1:])
		return
	}
	fs := flag.NewFlagSet("cfprobe", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, cfprobeUsage); fs.PrintDefaults() }
	cfgPath := fs.String("config", "", "client config (an entry): server, sni, http_path, secret_file, tls and fingerprint are read from it")
	server := fs.String("server", "", "host:port of the Cloudflare-fronted exit (default: the config's)")
	sni := fs.String("sni", "", "TLS server name if not the host of -server")
	httpPath := fs.String("http-path", "", "the exit's http_path (default: the config's)")
	keyFile := fs.String("key-file", "", "hstun secret file or the exit's cfprobe_key_file (default: the config's secret_file)")
	verify := fs.String("tls-verify", "", "system, ca_file or spki (default: the config's)")
	caFile := fs.String("ca-file", "", "CA file for -tls-verify ca_file")
	spki := fs.String("spki-sha256", "", "pin for -tls-verify spki")
	fp := fs.String("fingerprint", "", "baseline ClientHello profile (default: the config's, else chrome)")
	exps := fs.String("exp", "A,B,C,D", "experiments: A per-connection byte cut, B dependence on SNI/edge/fingerprint/ALPN/shape/records/pacing/ws, C idle and lifetime, D connection rate")
	budget := fs.String("budget", "50MB", "byte budget per run, both directions, handshakes included; strictly enforced")
	timeBudget := fs.Duration("time-budget", 25*time.Minute, "time budget per run")
	stall := fs.Duration("stall", 5*time.Second, "silence this long counts as a swallowed connection")
	minB := fs.String("min", "4KB", "smallest size of the threshold search")
	maxB := fs.String("max", "2MB", "largest size of the threshold search")
	res := fs.String("resolution", "2KB", "threshold search stops at this width")
	quick := fs.String("quick", "256KB", "size of the one-shot transfers of experiment B")
	fps := fs.String("fingerprints", "chrome,firefox,go,chrome_nopq", "profiles compared in B")
	edges := fs.String("edges", "", "comma list of edge IPs (ip or ip:port) compared in B (default: the config's connect list)")
	dial := fs.String("dial", "", "edge ip[:port] used by every other connection (default: resolve the server name; the config's first connect address if set)")
	own := fs.String("own-hosts", "", "comma list of other hostnames WE control on the same edge: full tests with that SNI and Host")
	sniList := fs.String("sni-list", "", "comma list of third-party names: TLS handshake only, no data is ever sent to them")
	front := fs.String("front-sni", "www.cloudflare.com", "SNI for the domain-fronting attempt (our Host header, one 1 KB request); - turns it off")
	dLevels := fs.String("d-levels", "2,5,10,20,40", "new connections per second tested in D")
	dSecs := fs.Int("d-secs", 20, "seconds per level in D")
	idles := fs.String("idles", "5s,15s,30s,60s,120s", "idle gaps tested in C")
	life := fs.Duration("life", 120*time.Second, "lifetime trickle length in C")
	seed := fs.Int64("seed", 0, "random order seed (0 = new each run)")
	label := fs.String("label", "", "free text stored in the record (a vantage point name)")
	out := fs.String("out", "", "append each run as one JSON line to this file (created 0600)")
	asJSON := fs.Bool("json", false, "print the run as JSON instead of the summary")
	repeat := fs.Duration("repeat", 0, "run again every this long (needs -out)")
	duration := fs.Duration("duration", 0, "with -repeat: stop after this long")
	quiet := fs.Bool("quiet", false, "no progress lines on stderr")
	_ = fs.Parse(args)

	cfg := cfprobe.Config{Version: version, Label: *label, Seed: *seed, Stall: *stall, TimeBudget: *timeBudget,
		DSecs: *dSecs, Life: *life, FrontSNI: *front, Fingerprint: *fp, SNI: *sni, Path: *httpPath, Server: *server,
		TLSVerify: *verify, CAFile: *caFile, SPKI: *spki, Dial: *dial}
	if *cfgPath != "" {
		cc, err := config.LoadClient(*cfgPath)
		if err != nil {
			fatal(err)
		}
		c := cc.Client
		pick := func(dst *string, v string) {
			if *dst == "" {
				*dst = v
			}
		}
		pick(&cfg.Server, c.Server)
		pick(&cfg.SNI, c.SNI)
		pick(&cfg.Path, c.HTTPPath)
		pick(&cfg.Fingerprint, c.TLSFingerprint)
		pick(&cfg.TLSVerify, c.TLSVerify)
		pick(&cfg.CAFile, c.CAFile)
		pick(&cfg.SPKI, c.SPKISHA256)
		pick(&cfg.UserAgent, c.UserAgent)
		if *keyFile == "" {
			if c.UserToken != "" {
				fatal(fmt.Errorf("the config is a per-user client: its key is not the exit's secret. Pass -key-file with the exit's cfprobe_key_file"))
			}
			*keyFile = c.SecretFile
		}
		if *edges == "" {
			cfg.Edges = append(cfg.Edges, c.Connect...)
		}
		if cfg.Dial == "" && len(c.Connect) > 0 {
			cfg.Dial = c.Connect[0]
		}
	}
	if *keyFile == "" {
		fatal(fmt.Errorf("cfprobe needs -key-file (or -config with a secret_file)"))
	}
	key, err := auth.LoadKeyFile(*keyFile)
	if err != nil {
		fatal(err)
	}
	cfg.Key = key
	var perr error
	num := func(name, s string) int64 {
		n, err := parseSize(s)
		if err != nil && perr == nil {
			perr = fmt.Errorf("-%s: %w", name, err)
		}
		return n
	}
	cfg.Budget, cfg.MinBytes, cfg.MaxBytes = num("budget", *budget), num("min", *minB), num("max", *maxB)
	cfg.Resolution, cfg.QuickBytes = num("resolution", *res), num("quick", *quick)
	cfg.Exps = splitList(strings.ToUpper(*exps))
	cfg.Fingerprints = splitList(*fps)
	if *edges != "" {
		cfg.Edges = splitList(*edges)
	}
	cfg.OwnHosts, cfg.SNIList = splitList(*own), splitList(*sniList)
	for _, s := range splitList(*dLevels) {
		n, e := strconv.Atoi(s)
		if e != nil || n < 1 || n > 500 {
			perr = fmt.Errorf("-d-levels: %q is not 1..500", s)
		}
		cfg.DLevels = append(cfg.DLevels, n)
	}
	for _, s := range splitList(*idles) {
		d, e := time.ParseDuration(s)
		if e != nil || d < time.Second || d > 10*time.Minute {
			perr = fmt.Errorf("-idles: %q is not 1s..10m", s)
		}
		cfg.Idles = append(cfg.Idles, d)
	}
	if perr != nil {
		fatal(perr)
	}
	if *repeat > 0 && *out == "" {
		fatal(fmt.Errorf("-repeat needs -out"))
	}
	if !*quiet {
		cfg.Log = func(f string, a ...any) { fmt.Fprintf(os.Stderr, time.Now().Format("15:04:05 ")+f+"\n", a...) }
	}
	ctx := stopContext()
	show := func(rec *cfprobe.Record, err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "hstun cfprobe:", err)
			return
		}
		note := ""
		if rec.Truncated != "" {
			note = " (stopped by the " + rec.Truncated + " budget)"
		}
		fmt.Fprintf(os.Stderr, "run done: %d results, %d of %d bytes, %.0f s%s\n", len(rec.Results), rec.SpentBytes, rec.BudgetBytes, float64(rec.ElapsedMs)/1000, note)
	}
	if *repeat > 0 {
		total := *duration
		if total <= 0 {
			total = *repeat
		}
		cfprobe.Repeat(ctx, cfg, *repeat, total, *out, show)
		return
	}
	rec, err := cfprobe.Run(ctx, cfg)
	if err != nil {
		fatal(err)
	}
	if *out != "" {
		if err := cfprobe.Append(*out, rec); err != nil {
			fatal(err)
		}
	}
	show(rec, nil)
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(rec)
		return
	}
	cfprobe.Summarize([]cfprobe.Record{*rec}, cfprobe.IranOffset).WriteText(os.Stdout)
}

func cfprobeReport(args []string) {
	fs := flag.NewFlagSet("cfprobe report", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the summary as JSON")
	tz := fs.Duration("tz-offset", cfprobe.IranOffset, "clock of the by-hour table, as an offset from UTC")
	// the file may come before or after the flags
	var files []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		files, args = args[:1], args[1:]
	}
	_ = fs.Parse(args)
	files = append(files, fs.Args()...)
	if len(files) != 1 {
		fatal(fmt.Errorf("usage: hstun cfprobe report [-json] [-tz-offset 3h30m] FILE"))
	}
	if err := cfprobe.Report(os.Stdout, files[0], *tz, *asJSON); err != nil {
		fatal(err)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseSize reads 4096, 4KB, 2MB, 50M, 1GB (binary multiples).
func parseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suf string
		m   int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(s, u.suf) {
			s, mult = strings.TrimSuffix(s, u.suf), u.m
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a size like 64KB or 50MB", s)
	}
	return n * mult, nil
}
