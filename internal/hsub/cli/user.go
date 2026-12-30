package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"hstun/internal/hsub/config"
	"hstun/internal/hsub/hline"
	"hstun/internal/hsub/users"
)

// stdin is where `--file -` reads from (a test hook).
var stdin io.Reader = os.Stdin

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// parseArgs parses flags that may come before or after the one positional argument (the user name).
func parseArgs(fs *flag.FlagSet, args []string, wantName bool) (string, error) {
	name := ""
	for {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if name != "" || !wantName {
			return "", fmt.Errorf("unexpected argument %q", rest[0])
		}
		name, args = rest[0], rest[1:]
	}
	if wantName && name == "" {
		return "", errors.New("a user name is required")
	}
	return name, nil
}

type hstunFlags struct {
	lines, pairs, names listFlag
}

func (h *hstunFlags) register(fs *flag.FlagSet) {
	fs.Var(&h.lines, "hstun", "hstun://... share line (repeatable)")
	fs.Var(&h.pairs, "hstun-pair", "hstun-pair:... code (repeatable)")
	fs.Var(&h.names, "hstun-name", "name for the matching --hstun-pair / --hstun line (repeatable, same order)")
}

// build turns the flags into stored lines. defName is used when a line has no name.
func (h *hstunFlags) build(defName string) ([]users.HLine, error) {
	var out []users.HLine
	nth := func(i int) string {
		if i < len(h.names) {
			return h.names[i]
		}
		return ""
	}
	for i, l := range h.lines {
		n := nth(i)
		norm, err := hline.Normalize(l, n)
		if err != nil {
			return nil, err
		}
		p, _ := hline.Parse(norm)
		if p.Name == "" {
			p.Name = defName
			norm = hline.Format(p.Body, p.Name)
		}
		out = append(out, users.HLine{Name: p.Name, Line: norm})
	}
	for i, c := range h.pairs {
		n := nth(len(h.lines) + i)
		if n == "" {
			n = defName
		}
		l, err := hline.FromPair(c, n)
		if err != nil {
			return nil, err
		}
		out = append(out, users.HLine{Name: n, Line: l})
	}
	return out, nil
}

func userURL(cfg *config.Config, u *users.User) string {
	p := "/" + cfg.BasePath + "/" + u.Token
	if cfg.PublicBase == "" {
		return p
	}
	return strings.TrimRight(cfg.PublicBase, "/") + p
}

// mirrorURLs are the user's URL on each configured mirror base.
func mirrorURLs(cfg *config.Config, u *users.User) []string {
	var out []string
	for _, m := range cfg.Mirrors {
		out = append(out, strings.TrimRight(m, "/")+"/"+cfg.BasePath+"/"+u.Token)
	}
	return out
}

var sizeRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([KMGT]I?B|B)?$`)

// parseSize reads 50GB, 1.5TB, 200MiB or plain bytes (decimal units, as hstun-ctl). "none" and "0" are 0.
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "none" || s == "0" {
		return 0, nil
	}
	m := sizeRe.FindStringSubmatch(strings.ToUpper(s))
	if m == nil {
		return 0, fmt.Errorf("%q is not a size (50GB, 1.5TB, 200MiB, bytes, or none)", s)
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, err
	}
	mul := float64(1)
	switch m[2] {
	case "KB":
		mul = 1e3
	case "MB":
		mul = 1e6
	case "GB":
		mul = 1e9
	case "TB":
		mul = 1e12
	case "KIB":
		mul = 1 << 10
	case "MIB":
		mul = 1 << 20
	case "GIB":
		mul = 1 << 30
	case "TIB":
		mul = 1 << 40
	}
	return int64(f * mul), nil
}

func fmtBytes(n int64) string {
	const k = 1000.0
	f := float64(n)
	switch {
	case n >= 1e12:
		return fmt.Sprintf("%.2f TB", f/(k*k*k*k))
	case n >= 1e9:
		return fmt.Sprintf("%.2f GB", f/(k*k*k))
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", f/(k*k))
	case n >= 1e3:
		return fmt.Sprintf("%.1f kB", f/k)
	}
	return fmt.Sprintf("%d B", n)
}

// parseExpire reads 30d, 12h, a date YYYY-MM-DD (the end of that day, UTC), a Unix time, or never.
func parseExpire(s string, now time.Time) (int64, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "" || s == "never" || s == "none" || s == "0":
		return 0, nil
	case strings.HasSuffix(s, "d") || strings.HasSuffix(s, "h"):
		n, err := strconv.Atoi(s[:len(s)-1])
		if err != nil || n <= 0 || n > 36500*24 {
			return 0, fmt.Errorf("expire %q: use 30d, 12h, a date YYYY-MM-DD or never", s)
		}
		d := time.Duration(n) * 24 * time.Hour
		if strings.HasSuffix(s, "h") {
			d = time.Duration(n) * time.Hour
		}
		return now.Add(d).Unix(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Add(24*time.Hour - time.Second).Unix(), nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 1e9 {
		return n, nil
	}
	return 0, fmt.Errorf("expire %q: use 30d, 12h, a date YYYY-MM-DD or never", s)
}

// parseSpec reads NODE/INBOUND or NODE/INBOUND:path1,path2.
func parseSpec(s string) (users.Attach, error) {
	spec, paths, _ := strings.Cut(s, ":")
	node, in, ok := strings.Cut(spec, "/")
	if !ok || node == "" || in == "" {
		return users.Attach{}, fmt.Errorf("%q: write NODE/INBOUND, or NODE/INBOUND:path1,path2 (hstun-ctl panel inbound list shows them)", s)
	}
	a := users.Attach{Node: node, Inbound: in}
	if paths != "" {
		a.Paths = strings.Split(paths, ",")
	}
	return a, nil
}

func state(u users.User, now time.Time) string {
	switch {
	case !u.Enabled:
		return "disabled"
	case u.Expire > 0 && now.Unix() >= u.Expire:
		return "expired"
	case u.Over:
		return "over quota"
	}
	return "enabled"
}

func attachSummary(u users.User) string {
	if len(u.Attach) == 0 {
		return "-"
	}
	var p []string
	for _, a := range u.Attach {
		x := a.Node + "/" + a.Inbound
		switch a.State {
		case "error":
			x += "!"
		case "cut":
			x += "(cut)"
		}
		p = append(p, x)
	}
	return strings.Join(p, " ")
}

func usedTotal(u users.User) string {
	up, down := u.UsedBytes()
	if u.Total > 0 {
		return fmt.Sprintf("%s / %s", fmtBytes(up+down), fmtBytes(u.Total))
	}
	return fmtBytes(up+down) + " / -"
}

func expireText(u users.User) string {
	if u.Expire == 0 {
		return "never"
	}
	return time.Unix(u.Expire, 0).UTC().Format("2006-01-02")
}

func cmdUser(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("user: add|list|show|set|attach|detach|reset-usage|rotate-token|disable|enable|remove|set-hstun")
	}
	sub, args := args[0], args[1:]
	fs := newFlagSet("user " + sub)
	cp := configFlag(fs)
	var (
		attach   listFlag
		hf       hstunFlags
		title    = fs.String("title", "", "profile title")
		note     = fs.String("note", "", "a note for you (not shown to the user)")
		interval = fs.Int("interval", 0, "update interval in hours")
		total    = fs.String("total", "", "one data quota for all attached inbounds together: 200GB, 1.5TB, none")
		expire   = fs.String("expire", "", "expiry: 30d, 12h, YYYY-MM-DD or never")
		reset    = fs.String("reset", "", "when the used data is zeroed: none, daily, weekly or monthly")
		resetDay = fs.Int("reset-day", 0, "monthly: the day of the month (1-28)")
		mbit     = fs.Int("mbit", 0, "speed limit per key in Mbit/s, for keys made after this (0 = none)")
		showURL  = fs.Bool("url", false, "print only the subscription URL")
		keep     = fs.Bool("keep-keys", false, "remove: leave the keys on the exits")
		add      = fs.Bool("add", false, "set-hstun: add to the existing lines instead of replacing them")
		clear    = fs.Bool("clear", false, "set-hstun: remove all lines added by hand")
		file     = fs.String("file", "", "set-hstun: replace the lines with the output of `hstun-ctl user lines` (a file, or - for stdin)")
		addFile  = fs.String("add-file", "", "set-hstun: add the lines of that output to the existing ones")
	)
	fs.Var(&attach, "attach", "add: attach an inbound, NODE/INBOUND or NODE/INBOUND:path1,path2 (repeatable)")
	hf.register(fs)
	positional := sub == "attach" || sub == "detach"
	var name string
	var rest []string
	var err error
	if positional {
		name, rest, err = parseNameAndRest(fs, args)
	} else {
		name, err = parseArgs(fs, args, sub != "list")
	}
	if err != nil {
		return err
	}
	cfg, err := config.Load(*cp)
	if err != nil {
		return err
	}
	path := cfg.UsersFile
	now := time.Now().UTC()
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	// parse the limits once (add and set share them)
	var (
		totalB, expireU int64
	)
	if given["total"] {
		if totalB, err = parseSize(*total); err != nil {
			return err
		}
	}
	if given["expire"] {
		if expireU, err = parseExpire(*expire, now); err != nil {
			return err
		}
	}
	if given["reset"] {
		switch *reset {
		case "none", "daily", "weekly", "monthly":
		default:
			return errors.New("--reset must be none, daily, weekly or monthly")
		}
	}
	if *resetDay < 0 || *resetDay > 28 || *mbit < 0 || *interval < 0 {
		return errors.New("--reset-day is 1-28; --mbit and --interval cannot be negative")
	}
	apply := func(u *users.User) {
		if given["title"] {
			u.Title = *title
		}
		if given["note"] {
			u.Note = *note
		}
		if given["interval"] {
			u.Interval = *interval
		}
		if given["total"] {
			u.Total = totalB
		}
		if given["expire"] {
			u.Expire = expireU
		}
		if given["reset"] {
			u.Reset = *reset
			if *reset == "none" {
				u.NextReset = 0
			}
		}
		if given["reset-day"] {
			u.ResetDay = *resetDay
		}
		if given["reset"] || given["reset-day"] {
			u.NextReset = 0 // the server sets the next time on its next pass
		}
		if given["mbit"] {
			u.Mbit = *mbit
		}
	}

	switch sub {
	case "add":
		if err := users.CheckNewName(name); err != nil {
			return err
		}
		lines, err := hf.build(name)
		if err != nil {
			return err
		}
		tok, err := users.NewToken()
		if err != nil {
			return err
		}
		u := users.User{Name: name, Token: tok, HStun: lines, Enabled: true, Created: now}
		apply(&u)
		for _, sp := range attach {
			a, err := parseSpec(sp)
			if err != nil {
				return err
			}
			u.Attach = append(u.Attach, a)
		}
		if err := users.Update(path, func(f *users.File) error {
			if f.Find(name) != nil {
				return fmt.Errorf("user %s exists", name)
			}
			for _, a := range u.Attach {
				f.DropRevoke(a.Node, a.Inbound, users.KeyName(name))
			}
			f.Users = append(f.Users, u)
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s added\n%s\n", name, userURL(cfg, &u))
		if cfg.PublicBase == "" {
			fmt.Fprintln(out, "(set public_base in the config to see the full URL)")
		}
		if len(u.Attach) == 0 {
			fmt.Fprintln(out, "No inbound is attached yet: the subscription is empty. Attach one: hstun-ctl panel user attach "+name+" NODE/INBOUND   (hstun-ctl panel inbound list)")
		} else {
			fmt.Fprintln(out, "The keys are made on the exits within a minute (hstun-ctl panel user show "+name+").")
		}
		fmt.Fprintln(out, "The URL is the user's secret: send it only to that user.")
		return nil
	case "set":
		if err := mutate(path, name, func(x *users.User) error { apply(x); return nil }); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s updated\n", name)
		return nil
	case "attach":
		if len(rest) == 0 {
			return errors.New("attach: give NODE/INBOUND (hstun-ctl panel inbound list shows them)")
		}
		var specs []users.Attach
		for _, r := range rest {
			a, err := parseSpec(r)
			if err != nil {
				return err
			}
			specs = append(specs, a)
		}
		if err := users.Update(path, func(f *users.File) error {
			x := f.Find(name)
			if x == nil {
				return fmt.Errorf("no user %s", name)
			}
			for _, a := range specs {
				f.DropRevoke(a.Node, a.Inbound, users.KeyName(name)) // attached again: the key stays
				done := false
				for i := range x.Attach {
					if x.Attach[i].Same(a) {
						x.Attach[i].Paths = a.Paths // attaching again changes the chosen paths
						done = true
					}
				}
				if !done {
					x.Attach = append(x.Attach, a)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: attached %s; the key is made on the exit within a minute\n", name, strings.Join(rest, ", "))
		return nil
	case "detach":
		if len(rest) == 0 {
			return errors.New("detach: give NODE/INBOUND")
		}
		var specs []users.Attach
		for _, r := range rest {
			a, err := parseSpec(r)
			if err != nil {
				return err
			}
			specs = append(specs, a)
		}
		if err := users.Update(path, func(f *users.File) error {
			u := f.Find(name)
			if u == nil {
				return fmt.Errorf("no user %s", name)
			}
			for _, a := range specs {
				found := false
				var keepA []users.Attach
				for _, x := range u.Attach {
					if x.Same(a) {
						found = true
						f.AddRevoke(x.Node, x.Inbound, users.KeyName(name), now.Unix())
						continue
					}
					keepA = append(keepA, x)
				}
				if !found {
					return fmt.Errorf("user %s has no %s/%s attached", name, a.Node, a.Inbound)
				}
				u.Attach = keepA
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: detached %s; the key is revoked on the exit within a minute\n", name, strings.Join(rest, ", "))
		return nil
	case "reset-usage":
		if err := mutate(path, name, func(x *users.User) error {
			for i := range x.Attach {
				x.Attach[i].NeedReset = true
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: the used data is zeroed on every exit within a minute\n", name)
		return nil
	case "list":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		if len(f.Users) == 0 {
			fmt.Fprintln(out, "no users yet (hstun-ctl panel user add NAME --attach NODE/INBOUND)")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATE\tINBOUNDS\tUSED / TOTAL\tEXPIRES\tCREATED")
		for _, u := range f.Users {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", u.Name, state(u, now), attachSummary(u), usedTotal(u), expireText(u), u.Created.Format("2006-01-02"))
		}
		return tw.Flush()
	case "show":
		f, err := users.Read(path)
		if err != nil {
			return err
		}
		u := f.Find(name)
		if u == nil {
			return fmt.Errorf("no user %s", name)
		}
		if *showURL {
			fmt.Fprintln(out, userURL(cfg, u))
			for _, m := range mirrorURLs(cfg, u) {
				fmt.Fprintln(out, m)
			}
			return nil
		}
		fmt.Fprintf(out, "name:      %s\nstate:     %s\ncreated:   %s\ntitle:     %s\n", u.Name, state(*u, now), u.Created.Format(time.RFC3339), u.Title)
		if u.Note != "" {
			fmt.Fprintf(out, "note:      %s\n", u.Note)
		}
		fmt.Fprintf(out, "expires:   %s\nused:      %s\n", expireText(*u), usedTotal(*u))
		if u.Reset != "" && u.Reset != "none" {
			next := "not set yet"
			if u.NextReset > 0 {
				next = time.Unix(u.NextReset, 0).UTC().Format("2006-01-02")
			}
			fmt.Fprintf(out, "reset:     %s (next %s)\n", u.Reset, next)
		}
		if u.Mbit > 0 {
			fmt.Fprintf(out, "speed:     %d Mbit/s per key\n", u.Mbit)
		}
		for _, a := range u.Attach {
			st := a.State
			if st == "" {
				st = "waiting for the first pass"
			}
			paths := "all paths"
			if len(a.Paths) > 0 {
				paths = "paths " + strings.Join(a.Paths, ",")
			}
			fmt.Fprintf(out, "inbound:   %s/%s  %s  %s  %d lines  used %s\n", a.Node, a.Inbound, st, paths, len(a.Lines), fmtBytes(a.Up+a.Down))
			if a.Err != "" {
				fmt.Fprintf(out, "           problem: %s\n", a.Err)
			}
		}
		for _, h := range u.HStun {
			p, _ := hline.Parse(h.Line)
			fmt.Fprintf(out, "hstun:     %s  [%s]  (added by hand)\n", h.Name, hline.KeyID(p.Body))
		}
		fmt.Fprintln(out, "(hstun-ctl panel user show NAME --url prints the secret URL)")
		return nil
	case "rotate-token":
		var u users.User
		if err := mutate(path, name, func(x *users.User) error {
			t, err := users.NewToken()
			if err != nil {
				return err
			}
			x.Token = t
			u = *x
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "new URL for %s (the old one stops working within a few seconds):\n%s\n", name, userURL(cfg, &u))
		return nil
	case "disable", "enable":
		on := sub == "enable"
		if err := mutate(path, name, func(x *users.User) error { x.Enabled = on; return nil }); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s %sd\n", name, sub)
		return nil
	case "remove":
		if err := users.Update(path, func(f *users.File) error {
			for i := range f.Users {
				if f.Users[i].Name == name {
					if !*keep {
						for _, a := range f.Users[i].Attach {
							f.AddRevoke(a.Node, a.Inbound, users.KeyName(name), now.Unix())
						}
					}
					f.Users = append(f.Users[:i], f.Users[i+1:]...)
					return nil
				}
			}
			return fmt.Errorf("no user %s", name)
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s removed\n", name)
		return nil
	case "set-hstun":
		lines, err := hf.build(name)
		if err != nil {
			return err
		}
		if *file != "" && *addFile != "" {
			return errors.New("use --file or --add-file, not both")
		}
		var imported []users.HLine
		if src := *file + *addFile; src != "" {
			if imported, err = readImport(src, name); err != nil {
				return err
			}
		}
		fileReplaces := *file != ""
		if len(lines)+len(imported) == 0 && !*clear {
			return errors.New("give --hstun, --hstun-pair, --file or --add-file (or --clear to remove all)")
		}
		if err := mutate(path, name, func(x *users.User) error {
			if *add || *addFile != "" {
				x.HStun = append(x.HStun, lines...)
			} else {
				x.HStun = lines
			}
			if fileReplaces && !*add {
				x.HStun = append(x.HStun, imported...)
			} else {
				x.HStun = appendNew(x.HStun, imported)
			}
			return nil
		}); err != nil {
			return err
		}
		fmt.Fprintf(out, "user %s: lines added by hand updated (inbounds attached with `user attach` need no lines)\n", name)
		return nil
	}
	return fmt.Errorf("unknown user command %q", sub)
}

// parseNameAndRest parses flags and then takes the first positional argument as the user name and the others as the rest.
func parseNameAndRest(fs *flag.FlagSet, args []string) (string, []string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return "", nil, err
		}
		r := fs.Args()
		if len(r) == 0 {
			break
		}
		pos = append(pos, r[0])
		args = r[1:]
	}
	if len(pos) == 0 {
		return "", nil, errors.New("a user name is required")
	}
	return pos[0], pos[1:], nil
}

// readImport reads `hstun-ctl user lines` output from a file or stdin (-) and returns the lines.
func readImport(src, defName string) ([]users.HLine, error) {
	var r io.Reader = stdin
	if src != "-" {
		f, err := os.Open(src)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, 1<<20+1))
	if err != nil {
		return nil, err
	}
	named, err := hline.ParseImport(b, defName)
	if err != nil {
		return nil, err
	}
	out := make([]users.HLine, len(named))
	for i, n := range named {
		out[i] = users.HLine{Name: n.Name, Line: n.Line}
	}
	return out, nil
}

// appendNew adds the lines whose code is not stored yet (the same code under another name is the same path;
// the stored name stays, use --file to rename).
func appendNew(have, add []users.HLine) []users.HLine {
	body := func(l string) string { p, _ := hline.Parse(l); return p.Body }
	seen := map[string]bool{}
	for _, h := range have {
		seen[body(h.Line)] = true
	}
	for _, h := range add {
		if b := body(h.Line); !seen[b] {
			seen[b] = true
			have = append(have, h)
		}
	}
	return have
}

func mutate(path, name string, fn func(*users.User) error) error {
	return users.Update(path, func(f *users.File) error {
		u := f.Find(name)
		if u == nil {
			return fmt.Errorf("no user %s", name)
		}
		return fn(u)
	})
}
