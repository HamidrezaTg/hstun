package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"hstun/internal/hsub/users"
)

// Runner runs a command and returns its standard output and error. Tests replace it.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)
}

// ExecRunner runs real commands, with a time limit and a plain locale so the output can be parsed.
type ExecRunner struct{ Timeout time.Duration }

func (r ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	t := r.Timeout
	if t == 0 {
		t = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C", "NO_COLOR=1", "TERM=dumb")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	return so.Bytes(), se.Bytes(), err
}

// Ctl finds and drives the hstun exits of this host.
type Ctl struct {
	Etc      string       // /etc
	CtlBin   string       // hstun-ctl
	Run      Runner       //
	HTTP     *http.Client // for each exit's admin /stats
	mu       sync.Mutex   // one change at a time: hstun-ctl rewrites files
	cacheMu  sync.Mutex
	cache    []Inbound
	cacheAt  time.Time
	CacheTTL time.Duration
}

// NewCtl returns a Ctl for the real host.
func NewCtl() *Ctl {
	return &Ctl{Etc: "/etc", CtlBin: "hstun-ctl", Run: ExecRunner{}, HTTP: &http.Client{Timeout: 4 * time.Second}, CacheTTL: 10 * time.Second}
}

var (
	idRe       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	pathIDRe   = regexp.MustCompile(`^[a-z0-9_-]{1,16}$`)
	expiresRe  = regexp.MustCompile(`^(\d{1,5}[dh]|\d{4}-\d{2}-\d{2}|never)$`)
	addrRe     = regexp.MustCompile(`^(\[[0-9a-fA-F:.]+\]|[A-Za-z0-9._-]+):\d{1,5}$`)
	labelRe    = regexp.MustCompile(`^[A-Za-z0-9._+ -]{1,32}$`)
	echKeyRe   = regexp.MustCompile(`^[A-Za-z0-9+/]{8,}={0,2}$`) // a base64 ECHConfigList; the length is checked where it is used
	unitLineRe = regexp.MustCompile(`^(\S+\.(?:service|path|timer))\s+(\S+)\s*$`)
)

// ErrNotFound is returned for an inbound, user or path that does not exist.
var ErrNotFound = errors.New("not found")

// BadRequestError is a rejected argument: the caller sent something wrong.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &BadRequestError{fmt.Sprintf(format, a...)} }

// readConf reads KEY=value lines of install.conf (values may be single-quoted).
func readConf(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
			v = v[1 : len(v)-1]
		}
		m[strings.TrimSpace(k)] = v
	}
	return m, nil
}

type serverToml struct {
	Server struct {
		Role        string   `toml:"role"`
		Listen      string   `toml:"listen"`
		Carriers    []string `toml:"carriers"`
		AdminListen string   `toml:"admin_listen"`
		UsersFile   string   `toml:"users_file"`
		UsageFile   string   `toml:"usage_file"`
		UserMaster  []string `toml:"user_master_files"`
	} `toml:"server"`
	Socks struct {
		UDP string `toml:"udp"`
	} `toml:"socks_exit"`
}

// instanceDirs lists /etc/hstun and /etc/hstun-NAME that hold an install.conf, as id -> directory.
func (c *Ctl) instanceDirs() (map[string]string, error) {
	ents, err := os.ReadDir(c.Etc)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range ents {
		n := e.Name()
		var id string
		switch {
		case n == "hstun":
			id = "default"
		case strings.HasPrefix(n, "hstun-"):
			id = strings.TrimPrefix(n, "hstun-")
		default:
			continue
		}
		if !idRe.MatchString(id) {
			continue
		}
		dir := filepath.Join(c.Etc, n)
		if st, err := os.Stat(filepath.Join(dir, "install.conf")); err == nil && st.Mode().IsRegular() {
			out[id] = dir
		}
	}
	return out, nil
}

func (c *Ctl) ctl(ctx context.Context, id string, args ...string) (string, string, error) {
	full := []string{}
	if id != "default" {
		full = append(full, "--name", id)
	}
	full = append(full, args...)
	so, se, err := c.Run.Run(ctx, c.CtlBin, full...)
	if err != nil {
		msg := strings.TrimSpace(string(se))
		if msg == "" {
			msg = strings.TrimSpace(string(so))
		}
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		return string(so), string(se), fmt.Errorf("hstun-ctl %s: %s", strings.Join(args[:min(2, len(args))], " "), cleanMsg(msg))
	}
	return string(so), string(se), nil
}

// cleanMsg keeps an hstun-ctl message but drops anything that looks like a key.
func cleanMsg(s string) string {
	s = strings.TrimPrefix(s, "[hstun] ")
	if strings.Contains(s, "hstun-pair:") || strings.Contains(s, "hstun://") {
		return "failed (output hidden)"
	}
	return s
}

// Inbounds returns every exit instance found on this host. The result is cached for CacheTTL.
func (c *Ctl) Inbounds(ctx context.Context) ([]Inbound, error) {
	c.cacheMu.Lock()
	if c.cache != nil && time.Since(c.cacheAt) < c.CacheTTL {
		out := append([]Inbound(nil), c.cache...)
		c.cacheMu.Unlock()
		return out, nil
	}
	c.cacheMu.Unlock()
	dirs, err := c.instanceDirs()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(dirs))
	for id := range dirs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Inbound, 0, len(ids))
	for _, id := range ids {
		in, ok := c.describe(ctx, id, dirs[id])
		if ok {
			out = append(out, in)
		}
	}
	c.cacheMu.Lock()
	c.cache, c.cacheAt = append([]Inbound(nil), out...), time.Now()
	c.cacheMu.Unlock()
	return out, nil
}

func (c *Ctl) invalidate() {
	c.cacheMu.Lock()
	c.cache = nil
	c.cacheMu.Unlock()
}

func (c *Ctl) describe(ctx context.Context, id, dir string) (Inbound, bool) {
	conf, err := readConf(filepath.Join(dir, "install.conf"))
	if err != nil {
		return Inbound{}, false
	}
	if conf["ROLE"] != "exit" {
		return Inbound{}, false // entries are not inbounds
	}
	in := Inbound{ID: id, Role: "exit", Mode: conf["MODE"], Domain: conf["DOMAIN"]}
	var st serverToml
	var errs []string
	if _, err := toml.DecodeFile(filepath.Join(dir, "server.toml"), &st); err != nil {
		errs = append(errs, "server.toml: "+err.Error())
	}
	in.Listen = st.Server.Listen
	in.Carriers = st.Server.Carriers
	in.UDP = st.Socks.UDP
	in.PerUserKeys = len(st.Server.UserMaster) > 0
	in.Counting = st.Server.UsageFile != "" && st.Server.UsersFile != ""
	if so, _, err := c.ctl(ctx, id, "status"); err == nil {
		in.Version, in.Units = parseStatus(so)
		in.Healthy = len(in.Units) > 0
		for _, u := range in.Units {
			if strings.HasSuffix(u.Name, ".service") && u.State != "active" && !strings.Contains(u.Name, "reload") {
				in.Healthy = false
			}
		}
	} else {
		errs = append(errs, err.Error())
	}
	if so, _, err := c.ctl(ctx, id, "path", "list"); err == nil {
		in.Paths = parsePaths(so)
	} else {
		errs = append(errs, err.Error())
	}
	if us, err := c.Users(ctx, id); err == nil {
		for _, u := range us {
			if u.State == "active" {
				in.Users++
			}
		}
	}
	if ss, err := c.sessionsAt(ctx, st.Server.AdminListen); err == nil {
		in.Sessions = len(ss)
	}
	in.Error = strings.Join(errs, "; ")
	return in, true
}

func parseStatus(s string) (version string, units []Unit) {
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Fields(l); len(f) >= 3 && f[0] == "binary" && f[1] == "hstun" {
			version = f[2]
			continue
		}
		if m := unitLineRe.FindStringSubmatch(strings.TrimRight(l, "\r")); m != nil {
			units = append(units, Unit{Name: m[1], State: m[2]})
		}
	}
	return
}

func splitList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parsePaths reads "hstun-ctl path list". A newer hstun-ctl adds a last column ECH (the header says so); before it the label ran to the end of the line.
func parsePaths(s string) []Path {
	var out []Path
	hasECH := false
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) > 0 && f[0] == "ID" {
			hasECH = f[len(f)-1] == "ECH"
			continue
		}
		if len(f) < 5 || strings.HasPrefix(l, "[hstun]") {
			continue
		}
		p := Path{ID: f[0], Address: f[1], TLS: f[2], Carriers: splitList(f[3]), Edges: splitList(f[4])}
		rest := f[5:]
		if hasECH && len(rest) > 0 {
			if e := rest[len(rest)-1]; e != "-" {
				p.ECH = e
			}
			rest = rest[:len(rest)-1]
		}
		p.Label = strings.Join(rest, " ")
		out = append(out, p)
	}
	return out
}

// Users lists the per-user keys of one inbound with their usage. When byte counting is on and the usage cannot be read, that is an error:
// zeros would look like "nobody used anything" and the panel would stop enforcing the quota. When counting is off the users are returned
// with Usage=false on each.
func (c *Ctl) Users(ctx context.Context, id string) ([]User, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	so, _, err := c.ctl(ctx, id, "user", "list")
	if err != nil {
		return nil, err
	}
	users := parseUserList(so)
	if !c.countingOn(id) {
		return users, nil
	}
	uo, _, err := c.ctl(ctx, id, "user", "usage", "--json")
	if err != nil {
		return nil, fmt.Errorf("usage is on but cannot be read: %w", err)
	}
	var doc struct {
		Users []struct {
			ID         string `json:"id"`
			Up         int64  `json:"up"`
			Down       int64  `json:"down"`
			Quota      int64  `json:"quota"`
			Reset      string `json:"reset"`
			PeriodEnd  int64  `json:"period_end"`
			LastSeen   int64  `json:"last_seen"`
			Sessions   int    `json:"sessions"`
			OverQuota  bool   `json:"over_quota"`
			LifetimeUp int64  `json:"lifetime_up"`
			LifetimeDn int64  `json:"lifetime_down"`
		} `json:"users"`
	}
	if err := json.Unmarshal([]byte(uo), &doc); err != nil {
		return nil, errors.New("usage is on but its output could not be read")
	}
	by := map[string]int{}
	for i := range users {
		by[users[i].ID] = i
	}
	for _, d := range doc.Users {
		if i, ok := by[d.ID]; ok {
			u := &users[i]
			u.Up, u.Down, u.Quota, u.Reset, u.PeriodEnd = d.Up, d.Down, d.Quota, d.Reset, d.PeriodEnd
			u.LastSeen, u.Sessions, u.OverQuota, u.LifetimeUp, u.LifetimeDn = d.LastSeen, d.Sessions, d.OverQuota, d.LifetimeUp, d.LifetimeDn
			u.Usage = true
		}
	}
	return users, nil
}

// countingOn reports whether the instance's server.toml has byte counting (users_file and usage_file).
func (c *Ctl) countingOn(id string) bool {
	dirs, err := c.instanceDirs()
	if err != nil {
		return false
	}
	var st serverToml
	if _, err := toml.DecodeFile(filepath.Join(dirs[id], "server.toml"), &st); err != nil {
		return false
	}
	return st.Server.UsageFile != "" && st.Server.UsersFile != ""
}

func parseUserList(s string) []User {
	var out []User
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		// ID NAME CREATED EXPIRES MBIT STATE ...
		if len(f) < 6 || f[0] == "ID" || strings.HasPrefix(l, "[hstun]") {
			continue
		}
		mb, err := strconv.Atoi(f[4])
		if err != nil || (f[5] != "active" && f[5] != "expired" && f[5] != "revoked") {
			continue
		}
		out = append(out, User{ID: f[0], Name: f[1], Created: f[2], Expires: f[3], Mbit: mb, State: f[5]})
	}
	return out
}

func (c *Ctl) check(id string) error {
	if id != "default" && !idRe.MatchString(id) {
		return ErrNotFound
	}
	dirs, err := c.instanceDirs()
	if err != nil {
		return err
	}
	if _, ok := dirs[id]; !ok {
		return ErrNotFound
	}
	return nil
}

func bytesArg(n int64) string {
	if n <= 0 {
		return "none"
	}
	return strconv.FormatInt(n, 10)
}

func checkReset(r string) error {
	switch r {
	case "none", "daily", "weekly", "monthly":
		return nil
	}
	return bad("reset must be none, daily, weekly or monthly")
}

// AddUser creates the user's key on the inbound, or, when an active user of that name exists, sets its limits (so it can be repeated).
func (c *Ctl) AddUser(ctx context.Context, id string, n NewUser) (User, error) {
	if err := c.check(id); err != nil {
		return User{}, err
	}
	if !users.SafeKeyName(n.Name) {
		return User{}, bad("a user name is 1-32 letters, digits, dot, dash or underscore")
	}
	if n.Expires != "" && !expiresRe.MatchString(n.Expires) {
		return User{}, bad("expires is 30d, 12h, a date YYYY-MM-DD or never")
	}
	if n.Mbit < 0 || n.Mbit > 100000 {
		return User{}, bad("mbit is a whole number from 0 to 100000")
	}
	if n.Quota < 0 {
		return User{}, bad("quota cannot be negative")
	}
	if n.Reset != "" {
		if err := checkReset(n.Reset); err != nil {
			return User{}, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	existing, err := c.Users(ctx, id)
	if err != nil {
		return User{}, err
	}
	for _, u := range existing {
		if u.Name == n.Name && u.State == "active" {
			p := UserPatch{}
			if n.Quota > 0 {
				q := n.Quota
				p.Quota = &q
			}
			if n.Reset != "" {
				r := n.Reset
				p.Reset = &r
			}
			if n.Expires != "" {
				e := n.Expires
				p.Expires = &e
			}
			if p.Quota != nil || p.Reset != nil || p.Expires != nil {
				if err := c.patchLocked(ctx, id, n.Name, p); err != nil {
					return User{}, err
				}
			}
			return c.userByName(ctx, id, n.Name)
		}
	}
	args := []string{"user", "add", n.Name}
	if n.Expires != "" && n.Expires != "never" {
		args = append(args, "--expires", n.Expires)
	}
	if n.Mbit > 0 {
		args = append(args, "--mbit", strconv.Itoa(n.Mbit))
	}
	if n.Quota > 0 {
		args = append(args, "--quota", bytesArg(n.Quota))
		r := n.Reset
		if r == "" {
			r = "none"
		}
		args = append(args, "--reset", r)
	}
	// the pair code on stdout holds the user's key: it is dropped here, the panel asks for lines when it needs them
	if _, _, err := c.ctl(ctx, id, args...); err != nil {
		return User{}, err
	}
	return c.userByName(ctx, id, n.Name)
}

func (c *Ctl) userByName(ctx context.Context, id, name string) (User, error) {
	us, err := c.Users(ctx, id)
	if err != nil {
		return User{}, err
	}
	var best *User
	for i := range us {
		if us[i].Name == name && (best == nil || us[i].State == "active") {
			best = &us[i]
		}
	}
	if best == nil {
		return User{}, ErrNotFound
	}
	return *best, nil
}

// PatchUser changes limits of an active user, or zeroes its counters.
func (c *Ctl) PatchUser(ctx context.Context, id, name string, p UserPatch) (User, error) {
	if err := c.check(id); err != nil {
		return User{}, err
	}
	if !users.SafeKeyName(name) {
		return User{}, ErrNotFound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	if err := c.patchLocked(ctx, id, name, p); err != nil {
		return User{}, err
	}
	return c.userByName(ctx, id, name)
}

func (c *Ctl) patchLocked(ctx context.Context, id, name string, p UserPatch) error {
	u, err := c.userByName(ctx, id, name)
	if err != nil {
		return err
	}
	args := []string{"user", "set", name}
	if p.Quota != nil {
		if *p.Quota < 0 {
			return bad("quota cannot be negative")
		}
		args = append(args, "--quota", bytesArg(*p.Quota))
	}
	if p.Reset != nil {
		if err := checkReset(*p.Reset); err != nil {
			return err
		}
		args = append(args, "--reset", *p.Reset)
	}
	if p.Expires != nil {
		if !expiresRe.MatchString(*p.Expires) {
			return bad("expires is 30d, 12h, a date YYYY-MM-DD or never")
		}
		args = append(args, "--expires", *p.Expires)
	}
	if len(args) > 3 {
		if u.State != "active" {
			return bad("user %s is %s; add it again", name, u.State)
		}
		if _, _, err := c.ctl(ctx, id, args...); err != nil {
			return err
		}
	}
	if p.ResetUsage {
		if _, _, err := c.ctl(ctx, id, "user", "reset-usage", name); err != nil {
			return err
		}
	}
	return nil
}

// RevokeUser revokes every active key of that name; the exit closes its sessions within seconds.
func (c *Ctl) RevokeUser(ctx context.Context, id, name string) error {
	if err := c.check(id); err != nil {
		return err
	}
	if !users.SafeKeyName(name) {
		return ErrNotFound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	u, err := c.userByName(ctx, id, name)
	if err != nil {
		return err
	}
	if u.State == "revoked" {
		return nil
	}
	_, _, err = c.ctl(ctx, id, "user", "revoke", name)
	return err
}

// UserLines returns the share lines of one active user. The result holds the user's key: private.
func (c *Ctl) UserLines(ctx context.Context, id, name string, paths []string, label string) (Lines, error) {
	if err := c.check(id); err != nil {
		return Lines{}, err
	}
	if !users.SafeKeyName(name) {
		return Lines{}, ErrNotFound
	}
	args := []string{"user", "lines", name, "--json"}
	for _, p := range paths {
		if !pathIDRe.MatchString(p) {
			return Lines{}, bad("a path id is 1-16 lowercase letters, digits, dash or underscore")
		}
	}
	if len(paths) > 0 {
		args = append(args, "--path", strings.Join(paths, ","))
	}
	if label != "" {
		if !labelRe.MatchString(label) {
			return Lines{}, bad("label is 1-32 letters, digits, space, dot, dash, plus or underscore")
		}
		args = append(args, "--label", label)
	}
	so, _, err := c.ctl(ctx, id, args...)
	if err != nil {
		return Lines{}, err
	}
	var l Lines
	if err := json.Unmarshal([]byte(so), &l); err != nil {
		return Lines{}, errors.New("hstun-ctl printed lines that could not be read")
	}
	return l, nil
}

// AddPath adds a public path.
func (c *Ctl) AddPath(ctx context.Context, id string, p NewPath) ([]Path, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	if !pathIDRe.MatchString(p.ID) {
		return nil, bad("a path id is 1-16 lowercase letters, digits, dash or underscore")
	}
	if !addrRe.MatchString(p.Address) {
		return nil, bad("the address must be HOST:PORT")
	}
	args := []string{"path", "add", p.ID, p.Address}
	if len(p.Carriers) > 0 {
		for _, x := range p.Carriers {
			if x != "ws" && x != "http" && x != "chunk" {
				return nil, bad("carriers are ws, http and chunk")
			}
		}
		args = append(args, "--carriers", strings.Join(p.Carriers, ","))
	}
	for _, e := range p.Edges {
		if !addrRe.MatchString(e) {
			return nil, bad("an edge is IP:PORT")
		}
	}
	if len(p.Edges) > 0 {
		args = append(args, "--connect", strings.Join(p.Edges, ","))
	}
	if p.TLS != "" {
		if p.TLS != "system" && p.TLS != "spki" {
			return nil, bad("tls is system or spki")
		}
		args = append(args, "--tls", p.TLS)
	}
	if p.Label != "" {
		if len(p.Label) > 24 || !labelRe.MatchString(p.Label) {
			return nil, bad("label is 1-24 letters, digits, space, dot, dash, plus or underscore")
		}
		args = append(args, "--label", p.Label)
	}
	if p.ECH != "" {
		if p.ECH != "cloudflare" && (len(p.ECH) > 6000 || !echKeyRe.MatchString(p.ECH)) {
			return nil, bad("ech is cloudflare or a base64 ECHConfigList")
		}
		args = append(args, "--ech", p.ECH)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	if _, _, err := c.ctl(ctx, id, args...); err != nil {
		return nil, err
	}
	return c.pathsOf(ctx, id)
}

// RemovePath removes a public path (the last one stays).
func (c *Ctl) RemovePath(ctx context.Context, id, pid string) ([]Path, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	if !pathIDRe.MatchString(pid) {
		return nil, ErrNotFound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	if _, _, err := c.ctl(ctx, id, "path", "remove", pid); err != nil {
		return nil, err
	}
	return c.pathsOf(ctx, id)
}

// ResetPaths goes back to the default paths.
func (c *Ctl) ResetPaths(ctx context.Context, id string) ([]Path, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.invalidate()
	if _, _, err := c.ctl(ctx, id, "path", "reset"); err != nil {
		return nil, err
	}
	return c.pathsOf(ctx, id)
}

func (c *Ctl) pathsOf(ctx context.Context, id string) ([]Path, error) {
	so, _, err := c.ctl(ctx, id, "path", "list")
	if err != nil {
		return nil, err
	}
	return parsePaths(so), nil
}

// Paths lists the public paths of one inbound.
func (c *Ctl) Paths(ctx context.Context, id string) ([]Path, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	return c.pathsOf(ctx, id)
}

// Sessions lists the clients connected to one inbound now.
func (c *Ctl) Sessions(ctx context.Context, id string) ([]Session, error) {
	if err := c.check(id); err != nil {
		return nil, err
	}
	dirs, err := c.instanceDirs()
	if err != nil {
		return nil, err
	}
	var st serverToml
	if _, err := toml.DecodeFile(filepath.Join(dirs[id], "server.toml"), &st); err != nil {
		return nil, err
	}
	return c.sessionsAt(ctx, st.Server.AdminListen)
}

func (c *Ctl) sessionsAt(ctx context.Context, admin string) ([]Session, error) {
	if admin == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+admin+"/stats", nil)
	if err != nil {
		return nil, err
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 4 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Sessions []struct {
			Name    string `json:"name"`
			Carrier string `json:"carrier"`
			IP      string `json:"ip"`
			Since   string `json:"since"`
			Streams int    `json:"streams"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(doc.Sessions))
	for _, s := range doc.Sessions {
		out = append(out, Session{Name: s.Name, Carrier: s.Carrier, IP: s.IP, Since: s.Since, Streams: s.Streams})
	}
	return out, nil
}
