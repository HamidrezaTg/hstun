package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/users"
)

// nodeAPI is the connection to one node; tests replace it.
var nodeAPI = func(n users.Node) panel.NodeAPI { return panel.NewHTTPNode(n) }

func readJoin(v string) (string, error) {
	if v == "" {
		return "", errors.New("give --join STRING, or --join - to read it from stdin (the join string holds the node's token)")
	}
	if v != "-" {
		return v, nil
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 64<<10))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func cmdNode(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("node: add|list|show|enable|disable|set-join|remove")
	}
	sub, args := args[0], args[1:]
	fs := newFlagSet("node " + sub)
	cp := configFlag(fs)
	join := fs.String("join", "", "the join string printed by `hstun-ctl node-agent install` (- reads stdin)")
	noCheck := fs.Bool("no-check", false, "add: do not ask the agent")
	force := fs.Bool("force", false, "remove: also when users have inbounds on this node (their keys on it are not revoked)")
	name, err := parseArgs(fs, args, sub != "list")
	if err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	path := cfg.UsersFile
	switch sub {
	case "add", "set-join":
		j, err := readJoin(*join)
		if err != nil {
			return err
		}
		n, err := panel.ParseNodeJoin(name, j)
		if err != nil {
			return err
		}
		if !*noCheck {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			api := nodeAPI(n)
			info, err := api.Info(ctx)
			if err != nil {
				return fmt.Errorf("the agent did not answer: %w (use --no-check to save the node anyway)", err)
			}
			ibs, err := api.Inbounds(ctx)
			if err != nil {
				return fmt.Errorf("the agent answered /v1/info but not /v1/inbounds: %w", err)
			}
			fmt.Fprintf(out, "agent %s on host %s: %d inbound(s)", info.Agent, info.Host, len(ibs))
			for _, ib := range ibs {
				fmt.Fprintf(out, " %s", ib.ID)
			}
			fmt.Fprintln(out)
		}
		if err := users.Update(path, func(f *users.File) error {
			cur := f.FindNode(name)
			if sub == "add" {
				if cur != nil {
					return fmt.Errorf("node %s exists (hstun-ctl panel node set-join %s --join - changes its address or token)", name, name)
				}
				f.Nodes = append(f.Nodes, n)
				return nil
			}
			if cur == nil {
				return fmt.Errorf("no node %s", name)
			}
			cur.Addr, cur.Token, cur.SPKI = n.Addr, n.Token, n.SPKI
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "node %s saved\n", name)
		return nil
	case "list":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		if len(f.Nodes) == 0 {
			fmt.Fprintln(out, "no nodes yet (on a host with hstun exits: hstun-ctl node-agent install; then: hstun-ctl panel node add NAME --join -)")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tADDRESS\tSTATE\tUSERS")
		for _, n := range f.Nodes {
			c := 0
			for _, u := range f.Users {
				for _, a := range u.Attach {
					if a.Node == n.Name {
						c++
						break
					}
				}
			}
			st := "enabled"
			if !n.Enabled {
				st = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", n.Name, n.Addr, st, c)
		}
		return tw.Flush()
	case "show":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		n := f.FindNode(name)
		if n == nil {
			return fmt.Errorf("no node %s", name)
		}
		fmt.Fprintf(out, "name:     %s\naddress:  %s\nadded:    %s\nenabled:  %v\n", n.Name, n.Addr, n.Added.Format(time.RFC3339), n.Enabled)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		api := nodeAPI(*n)
		info, err := api.Info(ctx)
		if err != nil {
			fmt.Fprintf(out, "agent:    not reachable: %v\n", err)
			return nil
		}
		fmt.Fprintf(out, "agent:    %s on %s, up %s\n", info.Agent, info.Host, (time.Duration(info.Uptime) * time.Second).String())
		return printInbounds(ctx, out, *n, api)
	case "enable", "disable":
		on := sub == "enable"
		return users.Update(path, func(f *users.File) error {
			n := f.FindNode(name)
			if n == nil {
				return fmt.Errorf("no node %s", name)
			}
			n.Enabled = on
			fmt.Fprintf(out, "node %s %sd\n", name, sub)
			return nil
		})
	case "remove":
		return users.Update(path, func(f *users.File) error {
			idx := -1
			for i := range f.Nodes {
				if f.Nodes[i].Name == name {
					idx = i
				}
			}
			if idx < 0 {
				return fmt.Errorf("no node %s", name)
			}
			var using []string
			for _, u := range f.Users {
				for _, a := range u.Attach {
					if a.Node == name {
						using = append(using, u.Name)
						break
					}
				}
			}
			if len(using) > 0 && !*force {
				return fmt.Errorf("node %s is used by %s; detach them first (hstun-ctl panel user detach), or --force to drop the attachments without revoking their keys", name, strings.Join(using, ", "))
			}
			for i := range f.Users {
				var keepA []users.Attach
				for _, a := range f.Users[i].Attach {
					if a.Node != name {
						keepA = append(keepA, a)
					}
				}
				f.Users[i].Attach = keepA
			}
			var keepR []users.Revoke
			for _, r := range f.Revoke {
				if r.Node != name {
					keepR = append(keepR, r)
				}
			}
			f.Revoke = keepR
			f.Nodes = append(f.Nodes[:idx], f.Nodes[idx+1:]...)
			fmt.Fprintf(out, "node %s removed\n", name)
			return nil
		})
	}
	return fmt.Errorf("unknown node command %q", sub)
}

func printInbounds(ctx context.Context, out io.Writer, n users.Node, api panel.NodeAPI) error {
	ibs, err := api.Inbounds(ctx)
	if err != nil {
		return err
	}
	if len(ibs) == 0 {
		fmt.Fprintln(out, "no hstun exits found on this node")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "INBOUND\tMODE\tLISTEN\tHSTUN\tHEALTHY\tUSERS\tSESSIONS\tPATHS")
	for _, ib := range ibs {
		var ps []string
		for _, p := range ib.Paths {
			ps = append(ps, p.ID)
		}
		fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%s\t%v\t%d\t%d\t%s\n", n.Name, ib.ID, ib.Mode, ib.Listen, ib.Version, ib.Healthy, ib.Users, ib.Sessions, strings.Join(ps, ","))
	}
	return tw.Flush()
}

func cmdInbound(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "list" {
		return errors.New("inbound: list [--node NAME]")
	}
	fs := newFlagSet("inbound list")
	cp := configFlag(fs)
	only := fs.String("node", "", "only this node")
	if err := fs.Parse(args[1:]); err != nil {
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
	if len(f.Nodes) == 0 {
		return errors.New("no nodes yet (hstun-ctl panel node add NAME --join -)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	found := false
	for _, n := range f.Nodes {
		if *only != "" && n.Name != *only {
			continue
		}
		found = true
		if !n.Enabled {
			fmt.Fprintf(out, "%s: disabled\n", n.Name)
			continue
		}
		if err := printInbounds(ctx, out, n, nodeAPI(n)); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", n.Name, err)
		}
	}
	if !found {
		return fmt.Errorf("no node %s", *only)
	}
	return nil
}
