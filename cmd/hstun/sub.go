package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"hstun/internal/agent"
	"hstun/internal/config"
)

// runSub talks to the admin page of a running agent (a client with subscription = "..."): it shows what the agent knows and asks it to
// refresh or to scan edges. Nothing here prints a secret; the agent's /stats holds none.
func runSub(args []string) {
	fs := flag.NewFlagSet("sub", flag.ExitOnError)
	path := fs.String("config", "", "client config file (with subscription and admin_listen)")
	asJSON := fs.Bool("json", false, "print the agent's raw answer")
	_ = fs.Parse(args)
	if *path == "" || fs.NArg() != 1 {
		fatal(fmt.Errorf("usage: hstun sub -config FILE show|refresh|paths|edges|scan [-json]"))
	}
	cfg, err := config.LoadClient(*path)
	if err != nil {
		fatal(err)
	}
	if cfg.Client.Subscription == "" || cfg.Client.AdminListen == "" {
		fatal(fmt.Errorf("the config needs subscription and admin_listen"))
	}
	base := "http://" + cfg.Client.AdminListen
	switch cmd := fs.Arg(0); cmd {
	case "refresh", "scan":
		ep := "/sub/refresh"
		if cmd == "scan" {
			ep = "/edges/scan"
		}
		req, _ := http.NewRequest(http.MethodPost, base+ep, nil)
		req.Header.Set(agent.AdminHeader, "1")
		b, code, err := doReq(req, 5*time.Minute)
		if err != nil {
			fatal(err)
		}
		fmt.Println(strings.TrimSpace(string(b)))
		if code != http.StatusOK {
			os.Exit(1)
		}
	case "show", "paths", "edges":
		req, _ := http.NewRequest(http.MethodGet, base+"/stats", nil)
		b, _, err := doReq(req, 10*time.Second)
		if err != nil {
			fatal(err)
		}
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(b)))
			return
		}
		var st struct {
			Agent agentDoc `json:"agent"`
		}
		if err := json.Unmarshal(b, &st); err != nil || st.Agent.Paths == nil && st.Agent.Subscription == nil {
			fatal(fmt.Errorf("the answer is not an agent's /stats (is subscription set in the running client's config?)"))
		}
		printSub(cmd, st.Agent)
	default:
		fatal(fmt.Errorf("unknown sub command %q (show, refresh, paths, edges, scan)", cmd))
	}
}

func doReq(req *http.Request, timeout time.Duration) ([]byte, int, error) {
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("the agent's admin page does not answer (is the client running?): %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, err
}

type agentDoc struct {
	Subscription map[string]any `json:"subscription"`
	Server       string         `json:"server"`
	Group        string         `json:"group"`
	Network      string         `json:"network"`
	Pin          string         `json:"pin"`
	Active       *struct {
		Name  string `json:"name"`
		Since int64  `json:"since"`
		Why   string `json:"why"`
	} `json:"active"`
	Race *struct {
		Winner  string `json:"winner"`
		TotalMs int64  `json:"total_ms"`
		Racers  []struct {
			Path      string `json:"path"`
			StartedMs int64  `json:"started_ms"`
			ConnectMs int    `json:"connect_ms"`
			SoakMs    int    `json:"soak_ms"`
			Result    string `json:"result"`
			Err       string `json:"err"`
		} `json:"racers"`
	} `json:"race"`
	Events []struct {
		At       time.Time `json:"at"`
		From, To string
		Why      string
	} `json:"events"`
	Paths []struct {
		Name, Carrier, Server string
		Active, Pinned        bool
		PingMs                *int     `json:"ping_ms"`
		DownMbit              float64  `json:"down_mbit"`
		UpMbit                float64  `json:"up_mbit"`
		SpeedAt               int64    `json:"speed_at"`
		Edges                 []string `json:"edges"`
		Verified              string   `json:"edges_verified"`
		VerifyAt              int64    `json:"edges_verified_at"`
		CheckAt               int64    `json:"edges_checked_at"`
	} `json:"paths"`
}

func ago(ms int64) string {
	if ms <= 0 {
		return "never"
	}
	d := time.Since(time.UnixMilli(ms)).Round(time.Minute)
	if d < time.Minute {
		return "now"
	}
	return d.String() + " ago"
}

func printSub(what string, d agentDoc) {
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	defer tw.Flush()
	switch what {
	case "show":
		fmt.Fprintf(tw, "server\t%s\n", d.Server)
		if d.Active != nil {
			fmt.Fprintf(tw, "active path\t%s (since %s, %s)\n", d.Active.Name, time.Unix(d.Active.Since, 0).Format("2006-01-02 15:04"), d.Active.Why)
		} else {
			fmt.Fprintf(tw, "active path\tnone yet\n")
		}
		if d.Pin != "" {
			fmt.Fprintf(tw, "pinned\t%s\n", d.Pin)
		}
		if t, _ := d.Subscription["title"].(string); t != "" {
			fmt.Fprintf(tw, "subscription\t%s\n", t)
		}
		if f, ok := d.Subscription["last_fetch"].(float64); ok {
			fmt.Fprintf(tw, "last fetch\t%s\n", ago(int64(f)))
		}
		if src, _ := d.Subscription["source"].(string); src != "" {
			n, _ := d.Subscription["mirrors"].(float64)
			fmt.Fprintf(tw, "fetched from\t%s (%d mirror(s) known)\n", src, int(n))
		}
		if e, _ := d.Subscription["last_error"].(string); e != "" {
			fmt.Fprintf(tw, "last error\t%s\n", e)
		}
		rep := "off"
		if on, _ := d.Subscription["reports"].(bool); on {
			rep = "on"
		} else if asked, _ := d.Subscription["report_requested"].(bool); !asked {
			rep = "not asked by the subscription"
		}
		fmt.Fprintf(tw, "diagnostics reports\t%s\n", rep)
		if f, ok := d.Subscription["last_report_try"].(float64); ok {
			fmt.Fprintf(tw, "last report\t%s\n", ago(int64(f)))
		}
		fmt.Fprintf(tw, "paths\t%d (hstun sub paths)\n", len(d.Paths))
		if r := d.Race; r != nil {
			w := r.Winner
			if w == "" {
				w = "nobody passed"
			}
			fmt.Fprintf(tw, "last race\t%s in %d ms\n", w, r.TotalMs)
			for _, x := range r.Racers {
				line := fmt.Sprintf("%s: %s", x.Path, x.Result)
				if x.ConnectMs > 0 {
					line += fmt.Sprintf(" (started +%d ms, connect %d ms, echo %d ms)", x.StartedMs, x.ConnectMs, x.SoakMs)
				} else if x.Err != "" {
					line += " (" + x.Err + ")"
				}
				fmt.Fprintf(tw, "\t%s\n", line)
			}
		}
		for _, e := range d.Events {
			fmt.Fprintf(tw, "switch\t%s: %s -> %s (%s)\n", e.At.Format("01-02 15:04"), e.From, e.To, e.Why)
		}
	case "paths":
		fmt.Fprintln(tw, "PATH\tCARRIER\tSERVER\tPING\tDOWN\tUP\tSPEED TEST\t")
		for _, p := range d.Paths {
			name := p.Name
			switch {
			case p.Active && p.Pinned:
				name += " [active, pinned]"
			case p.Active:
				name += " [active]"
			case p.Pinned:
				name += " [pinned]"
			}
			ping, down, up := "-", "-", "-"
			if p.PingMs != nil {
				ping = fmt.Sprintf("%d ms", *p.PingMs)
			}
			if p.DownMbit > 0 {
				down, up = fmt.Sprintf("%.1f", p.DownMbit), fmt.Sprintf("%.1f", p.UpMbit)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", name, p.Carrier, p.Server, ping, down, up, ago(p.SpeedAt))
		}
	case "edges":
		fmt.Fprintf(tw, "network\t%s\n\n", d.Network)
		fmt.Fprintln(tw, "PATH\tVERIFIED\tWHEN\tCHECKED\tEDGES (best first)\t")
		any := false
		for _, p := range d.Paths {
			if len(p.Edges) == 0 {
				continue
			}
			any = true
			v := p.Verified
			if v == "" {
				v = "-"
			}
			e := strings.Join(p.Edges[:min(3, len(p.Edges))], " ")
			if len(p.Edges) > 3 {
				e += fmt.Sprintf(" (+%d)", len(p.Edges)-3)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t\n", p.Name, v, ago(p.VerifyAt), ago(p.CheckAt), e)
		}
		if !any {
			fmt.Fprintln(tw, "(no Cloudflare edges stored on this network yet; hstun sub scan looks for some)")
		}
	}
}
