package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"hstun/internal/hsub/agent"
)

const agentUsage = `hstun node-agent: the node agent (runs on a host that has hstun exits)

  hstun node-agent init --listen HOST:PORT [--advertise HOST:PORT] [--allow IP|CIDR]... [--dir DIR] [--force]
                                   write the config, certificate and token; print the join string for the panel
  hstun node-agent serve [-config FILE]  run the agent (the systemd unit does this)
  hstun node-agent show-join [-config FILE]    print the join string again (it holds the token: private)
  hstun node-agent rotate-token [-config FILE] new token; restart the agent, then give the panel the new join string
  hstun node-agent inbounds [-config FILE]     print what the agent finds on this host (JSON), without serving
`

const defaultAgentConfig = agent.DefaultDir + "/agent.toml"

func cmdAgent(args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, agentUsage)
		return errors.New("an agent command is required")
	}
	switch args[0] {
	case "init":
		return agentInit(args[1:], out)
	case "serve":
		return agentServe(args[1:])
	case "show-join":
		return agentJoin(args[1:], out, false)
	case "rotate-token":
		return agentJoin(args[1:], out, true)
	case "inbounds":
		return agentInbounds(args[1:], out)
	case "help", "-h", "--help":
		fmt.Fprint(out, agentUsage)
		return nil
	}
	fmt.Fprint(out, agentUsage)
	return fmt.Errorf("unknown agent command %q", args[0])
}

func agentConfigFlag(fs interface {
	String(string, string, string) *string
}) *string {
	def := firstEnv("HSTUN_NODE_AGENT_CONFIG", "HSUB_AGENT_CONFIG")
	if def == "" {
		def = defaultAgentConfig
	}
	return fs.String("config", def, "agent config file")
}

func agentInit(args []string, out io.Writer) error {
	fs := newFlagSet("agent init")
	listen := fs.String("listen", "", "HOST:PORT to listen on (for example the Tailscale address and a port)")
	adv := fs.String("advertise", "", "HOST:PORT the panel uses (default: --listen)")
	dir := fs.String("dir", agent.DefaultDir, "directory for the config, certificate and token")
	force := fs.Bool("force", false, "overwrite an existing setup (the panel needs the new join string)")
	var allow listFlag
	fs.Var(&allow, "allow", "only accept the panel from this address or CIDR (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *listen == "" {
		return errors.New("--listen HOST:PORT is required")
	}
	join, err := agent.Init(agent.InitOptions{Dir: *dir, Listen: *listen, Advertise: *adv, Allow: allow, Force: *force})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "agent set up in %s\n\nGive this join string to the panel (it holds the token: private):\n\n%s\n\n", *dir, join)
	fmt.Fprintf(out, "Then start it: systemctl enable --now hstun-node-agent\n")
	return nil
}

func agentServe(args []string) error {
	fs := newFlagSet("agent serve")
	cp := agentConfigFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := agent.LoadConfig(*cp)
	if err != nil {
		return err
	}
	agent.Version = Version
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return agent.Serve(ctx, c, log)
}

func agentJoin(args []string, out io.Writer, rotate bool) error {
	fs := newFlagSet("agent join")
	cp := agentConfigFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	var j string
	var err error
	if rotate {
		j, err = agent.RotateToken(*cp)
	} else {
		j, err = agent.ShowJoin(*cp)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(out, j)
	if rotate {
		fmt.Fprintln(os.Stderr, "new token written; restart the agent (systemctl restart hstun-node-agent) and give the panel this join string")
	}
	return nil
}

func agentInbounds(args []string, out io.Writer) error {
	fs := newFlagSet("agent inbounds")
	cp := agentConfigFlag(fs)
	etc := fs.String("etc", "", "config base directory (default /etc)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctl := agent.NewCtl()
	if _, err := os.Stat(*cp); err == nil {
		if c, err := agent.LoadConfig(*cp); err == nil {
			ctl.Etc, ctl.CtlBin = c.EtcDir, c.CtlBin
		}
	}
	if *etc != "" {
		ctl.Etc = filepath.Clean(*etc)
	}
	ctl.CacheTTL = 0
	in, err := ctl.Inbounds(context.Background())
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(map[string]any{"inbounds": in}, "", "  ")
	fmt.Fprintln(out, string(b))
	return nil
}
