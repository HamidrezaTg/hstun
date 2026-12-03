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

	"hstun/internal/config"
	usg "hstun/internal/usage"
)

// runUsage is `hstun usage`: the per-user byte counters of an exit, from its admin
// listener when the server answers, else from the usage file (at most a minute old).
// hstun-ctl user usage and user list call it; the output holds no keys.
func runUsage(args []string) {
	fs := flag.NewFlagSet("usage", flag.ExitOnError)
	path := fs.String("config", "", "the exit's server.toml")
	user := fs.String("user", "", "only this user (name or 12-character id)")
	asJSON := fs.Bool("json", false, "JSON: one object for -user (up, down, quota, expires), else {\"users\":[...]}")
	tsv := fs.Bool("tsv", false, "tab-separated lines for scripts: id name used quota last_seen expires period_end over_quota")
	exit := fs.String("exit", "", "label put into the JSON of -user (the exit's name; hsub keeps one record per exit)")
	_ = fs.Parse(args)
	if *path == "" {
		fmt.Fprintln(os.Stderr, "usage: hstun usage -config server.toml [-user NAME] [-json|-tsv] [-exit LABEL]")
		os.Exit(2)
	}
	cfg, err := config.LoadServer(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	reports, err := loadUsage(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hstun usage:", err)
		os.Exit(1)
	}
	if *user != "" {
		var hit []usg.UserReport
		for _, r := range reports {
			if r.Name == *user || r.ID == strings.ToLower(*user) {
				hit = append(hit, r)
			}
		}
		if len(hit) == 0 {
			fmt.Fprintf(os.Stderr, "hstun usage: no user %q (no usage counted yet and not in users.tsv)\n", *user)
			os.Exit(1)
		}
		reports = hit
	}
	switch {
	case *asJSON && *user != "":
		r := reports[0]
		out := struct {
			usg.UserReport
			Exit    string `json:"exit,omitempty"`
			Updated int64  `json:"updated"`
		}{r, *exit, time.Now().Unix()}
		_ = json.NewEncoder(os.Stdout).Encode(out)
	case *asJSON:
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"now": time.Now().Unix(), "users": reports})
	case *tsv:
		for _, r := range reports {
			fmt.Printf("%s\t%s\t%d\t%d\t%d\t%d\t%d\t%t\n", r.ID, dash(r.Name), r.Total, r.Quota, r.LastSeen, r.Expires, r.PeriodEnd, r.OverQuota)
		}
	default:
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tUP\tDOWN\tUSED/QUOTA\tRESET\tPERIOD ENDS\tLAST SEEN\tSESSIONS")
		for _, r := range reports {
			q := "no quota"
			if r.Quota > 0 {
				q = fmt.Sprintf("%s of %s (%d%%)", human(r.Total), human(r.Quota), r.Total*100/r.Quota)
			} else {
				q = human(r.Total)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n", r.ID, dash(r.Name), human(r.Up), human(r.Down), q, dash(r.Reset), when(r.PeriodEnd), when(r.LastSeen), r.Sessions)
		}
		_ = tw.Flush()
	}
}

func loadUsage(cfg *config.ServerFile) ([]usg.UserReport, error) {
	if a := cfg.Server.AdminListen; a != "" {
		c := &http.Client{Timeout: 2 * time.Second}
		if resp, err := c.Get("http://" + a + "/usage"); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var v struct {
					Users []usg.UserReport `json:"users"`
				}
				if b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20)); err == nil && json.Unmarshal(b, &v) == nil {
					return v.Users, nil
				}
			}
		}
	}
	if cfg.Server.UsageFile == "" {
		return nil, fmt.Errorf("the server is not running and server.toml has no usage_file: byte counting is off (hstun-ctl user set NAME --quota ... turns it on)")
	}
	m, err := usg.New(usg.NewPolicies(cfg.Server.UsersFile), cfg.Server.UsageFile)
	if err != nil {
		return nil, err
	}
	return m.Report(), nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func when(unix int64) string {
	if unix <= 0 {
		return "-"
	}
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04")
}

func human(b uint64) string {
	const k = 1000.0
	f := float64(b)
	switch {
	case f >= k*k*k*k:
		return fmt.Sprintf("%.2f TB", f/(k*k*k*k))
	case f >= k*k*k:
		return fmt.Sprintf("%.2f GB", f/(k*k*k))
	case f >= k*k:
		return fmt.Sprintf("%.1f MB", f/(k*k))
	case f >= k:
		return fmt.Sprintf("%.1f kB", f/k)
	}
	return fmt.Sprintf("%d B", b)
}
