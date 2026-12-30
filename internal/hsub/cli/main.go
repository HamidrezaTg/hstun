// Package cli is `hstun panel ...` and `hstun node-agent ...`: the panel for hstun exits (nodes, inbounds, users, quotas), its web page,
// and the subscription server, plus the agent that runs on every node. It was the separate hsub project before it joined hstun.
package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/server"
	"hstun/internal/hsub/users"
	"hstun/internal/hsub/web"
)

// Version is the hstun version, set by the hstun command.
var Version = "dev"

const defaultConfig = "/etc/hstun-panel/panel.toml"

const usage = `hstun panel (hstun %s): the panel for hstun exits (nodes, inbounds, users) and the subscription server

  hstun panel serve   [-config FILE]     run the panel (talks to the node agents) and the subscription server
  hstun panel check   [-config FILE]     check the config and the users file
  hstun panel web set-password [--user NAME] [--random | --password-file F|-]   the web panel's admin account
  hstun panel web show                   whether the web panel is on, where it listens, its address
  hstun panel node add NAME --join STRING|-     add a node (the join string comes from "hstun-ctl node-agent install" on that host)
  hstun panel node list | show NAME | enable NAME | disable NAME | set-join NAME --join STRING|- | remove NAME [--force]
  hstun panel inbound list [--node NAME] the inbounds every node runs (asks the agents)
  hstun panel user add NAME [--attach NODE/INBOUND[:path,path]]... [--total 200GB] [--expire 30d|DATE|never]
               [--reset none|daily|weekly|monthly] [--reset-day N] [--mbit N] [--title T] [--note N] [--interval H]
  hstun panel user set NAME [the same limits]   change a user
  hstun panel user attach NAME NODE/INBOUND...  give inbounds to a user (the key is made on the exit)
  hstun panel user detach NAME NODE/INBOUND...  take them away (the key is revoked)
  hstun panel user list | show NAME [--url] | rotate-token NAME | disable NAME | enable NAME | reset-usage NAME
  hstun panel user remove NAME [--keep-keys]    delete the user and revoke its keys
  hstun panel user set-hstun NAME [--add] [--clear] [--hstun L] [--hstun-pair P --hstun-name N]   lines added by hand
  hstun panel report  [--user NAME] [--since 24h|7d] [--json]   summaries of PTunnel diagnostics reports
  hstun panel report show NAME [--last N]       raw reports (pretty JSON, logs included)
  hstun panel report --notify            send report flags (once per problem per day) to Telegram
  hstun panel notify set --telegram-token-file F --chat-id N | test | off | status
  hstun panel asn-update [--url URL]     download the IP-to-ASN table (iptoasn.com) into data_dir

The config is read from -config, $HSTUN_PANEL_CONFIG or ` + defaultConfig + `.
On a host, hstun-ctl runs these as the service user: hstun-ctl panel ...
`

// RunPanel runs `hstun panel ARGS`.
func RunPanel(args []string, out, errw io.Writer) error { return run(args, out, errw) }

// RunNodeAgent runs `hstun node-agent ARGS`.
func RunNodeAgent(args []string, out io.Writer) error { return cmdAgent(args, out) }

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintf(errw, usage, Version)
		return errors.New("a panel command is required")
	}
	switch args[0] {
	case "serve":
		return cmdServe(args[1:])
	case "check":
		return cmdCheck(args[1:], out)
	case "web":
		return cmdPanel(args[1:], out)
	case "node":
		return cmdNode(args[1:], out)
	case "inbound":
		return cmdInbound(args[1:], out)
	case "user":
		return cmdUser(args[1:], out)
	case "report":
		return cmdReport(args[1:], out)
	case "notify":
		return cmdNotify(args[1:], out)
	case "asn-update":
		return cmdASNUpdate(args[1:], out)
	case "help", "-h", "--help":
		fmt.Fprintf(out, usage, Version)
		return nil
	}
	fmt.Fprintf(errw, usage, Version)
	return fmt.Errorf("unknown command %q", args[0])
}

func configFlag(fs *flag.FlagSet) *string {
	def := firstEnv("HSTUN_PANEL_CONFIG", "HSUB_CONFIG")
	if def == "" {
		def = defaultConfig
	}
	return fs.String("config", def, "config file")
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func cmdServe(args []string) error {
	fs := newFlagSet("serve")
	cp := configFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	for _, d := range cfg.Deprecated() {
		log.Warn("ignored config key (the 3x-ui sync was removed)", "key", d)
	}
	rec := panel.New(cfg.UsersFile, log)
	rec.Interval = cfg.ReconcileEvery.D()
	s, err := server.New(cfg, log, server.Options{OnChange: func() {
		if users.StatStamp(cfg.UsersFile) != rec.OwnStamp() { // not our own write
			rec.Kick()
		}
	}})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if h, _, _ := net.SplitHostPort(cfg.Listen); !isLoopback(h) {
		log.Warn("listening on a non-loopback address: put TLS in front and firewall the port", "listen", cfg.Listen)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go s.Watch(ctx)
	go rec.Run(ctx)
	hs := s.HTTPServer()
	errc := make(chan error, 2)
	go func() { errc <- hs.Serve(ln) }()
	log.Info("hstun panel listening", "version", Version, "listen", cfg.Listen)

	var ws *http.Server
	var wp *web.Web
	if cfg.Panel.Enabled {
		wp, err = web.New(web.Options{Cfg: cfg, Settings: s.Settings, OnSettings: s.ReloadSettings, Rec: rec, Log: log, Version: Version})
		if err != nil {
			return err
		}
		pln, err := net.Listen("tcp", cfg.Panel.Listen)
		if err != nil {
			return fmt.Errorf("panel: %w", err)
		}
		if _, err := web.ReadAuth(cfg.Panel.AuthFile); err != nil {
			log.Warn("the panel has no admin account yet, nobody can log in: run hstun-ctl panel web set-password", "auth_file", cfg.Panel.AuthFile)
		}
		ws = wp.HTTPServer()
		tls := cfg.Panel.TLSCert != ""
		if h, _, _ := net.SplitHostPort(cfg.Panel.Listen); !isLoopback(h) && !tls && !cfg.Panel.TrustProxy.On() {
			log.Warn("the panel listens on a non-loopback address without TLS: use a private network (Tailscale, VPN), or set tls_cert and tls_key, or put TLS in front", "listen", cfg.Panel.Listen)
		}
		go func() {
			if tls {
				errc <- ws.ServeTLS(pln, cfg.Panel.TLSCert, cfg.Panel.TLSKey)
			} else {
				errc <- ws.Serve(pln)
			}
		}()
		log.Info("panel listening", "listen", cfg.Panel.Listen, "tls", tls)
	}
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ws != nil {
		_ = ws.Shutdown(sctx)
		wp.Close(sctx)
	}
	if err := hs.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func isLoopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func cmdCheck(args []string, out io.Writer) error {
	fs := newFlagSet("check")
	cp := configFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	f, err := users.Read(cfg.UsersFile)
	if err != nil {
		return err
	}
	if w := users.CheckMode(cfg.UsersFile); w != "" {
		fmt.Fprintln(out, "warning:", w)
	}
	for _, d := range cfg.Deprecated() {
		fmt.Fprintln(out, "warning: ignored (the 3x-ui sync was removed):", d)
	}
	// a web page with TLS must be able to load its certificate: a bad path would stop the whole service (the subscriptions too)
	if cfg.Panel.Enabled && cfg.Panel.TLSCert != "" {
		if _, err := tls.LoadX509KeyPair(cfg.Panel.TLSCert, cfg.Panel.TLSKey); err != nil {
			return fmt.Errorf("panel tls_cert/tls_key: %w", err)
		}
	}
	fmt.Fprintf(out, "ok: config %s, %d users and %d nodes in %s\n", *cp, len(f.Users), len(f.Nodes), cfg.UsersFile)
	return nil
}

// firstEnv returns the first of the named environment variables that is set.
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}
