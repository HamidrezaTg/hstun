// Package server is the hsub HTTP side: one secret URL per user, a decoy 404 for everything else.
package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hstun/internal/hsub/asn"
	"hstun/internal/hsub/config"
	"hstun/internal/hsub/reports"
	"hstun/internal/hsub/subs"
	"hstun/internal/hsub/users"
)

const defaultDecoy = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>404 Not Found</title></head>
<body><h1>Not Found</h1><p>The requested URL was not found on this server.</p></body></html>
`

// Server serves subscriptions.
type Server struct {
	cfg   *config.Config
	log   *slog.Logger
	lim   *limiter
	decoy []byte
	now   func() time.Time
	sleep func(time.Duration)

	users atomic.Pointer[users.File]
	mu    sync.Mutex // guards stamp
	stamp users.Stamp

	// live is the config with the web panel's settings (settings_file) on top: announcement, mirrors, title, interval.
	live     atomic.Pointer[config.Config]
	setStamp users.Stamp

	store    *reports.Store
	onChange func()

	rmu     sync.Mutex
	lastRep map[string]time.Time // user -> last accepted report

	amu      sync.Mutex // guards the ASN table and its per-user daily counters
	asnDB    *asn.DB
	asnStamp users.Stamp
	asnCheck time.Time
	asnSeen  bool
	asnDay   string
	asnCount map[string]int
}

// Options are test hooks.
type Options struct {
	Now   func() time.Time
	Sleep func(time.Duration)
	// OnChange is called after the users file was re-read because somebody else changed it (a CLI command, a hand edit).
	OnChange func()
}

// New builds a Server and loads the users file.
func New(cfg *config.Config, log *slog.Logger, o Options) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, log: log, now: o.Now, sleep: o.Sleep, decoy: []byte(defaultDecoy), onChange: o.OnChange}
	if s.now == nil {
		s.now = time.Now
	}
	if s.sleep == nil {
		s.sleep = time.Sleep
	}
	s.lastRep = map[string]time.Time{}
	s.asnCount = map[string]int{}
	if cfg.Reports {
		s.store = reports.NewStore(cfg.DataDir, cfg.ReportDays, cfg.ReportMaxMB, s.now)
	}
	s.lim = newLimiter(cfg.Rate.PerMinute, cfg.Rate.Burst, s.now)
	if cfg.Decoy.HTMLFile != "" {
		b, err := os.ReadFile(cfg.Decoy.HTMLFile)
		if err != nil {
			return nil, fmt.Errorf("decoy html_file: %w", err)
		}
		if len(b) > 64<<10 {
			return nil, fmt.Errorf("decoy html_file is larger than 64 KiB")
		}
		s.decoy = b
	}
	if err := s.ReloadSettings(); err != nil {
		return nil, err
	}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	if s.store != nil {
		if err := s.store.Prune(); err != nil {
			log.Warn("report retention failed", "err", err)
		}
	}
	return s, nil
}

// ReloadSettings re-reads the settings the web panel changed (settings_file). A broken file keeps the previous ones.
func (s *Server) ReloadSettings() error {
	st := users.StatStamp(s.cfg.SettingsFile)
	o, err := config.ReadOverlay(s.cfg.SettingsFile)
	if err != nil {
		return err
	}
	c, err := o.Apply(s.cfg)
	if err != nil {
		return err
	}
	s.live.Store(c)
	s.mu.Lock()
	s.setStamp = st
	s.mu.Unlock()
	return nil
}

// Settings is the config as it applies now, including the settings made in the panel.
func (s *Server) Settings() *config.Config { return s.live.Load() }

// Reload re-reads the users file. On an error the previous users stay active.
func (s *Server) Reload() error {
	st := users.StatStamp(s.cfg.UsersFile)
	f, err := users.Read(s.cfg.UsersFile)
	if err != nil {
		return err
	}
	if w := users.CheckMode(s.cfg.UsersFile); w != "" {
		s.log.Warn(w)
	}
	s.users.Store(f)
	s.mu.Lock()
	s.stamp = st
	s.mu.Unlock()
	s.log.Info("users loaded", "count", len(f.Users))
	return nil
}

// Watch reloads the users file when its mtime or size changes (polled) and on SIGHUP, until ctx ends.
func (s *Server) Watch(ctx context.Context) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	t := time.NewTicker(s.cfg.ReloadPoll.D())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
			s.reloadLogged("SIGHUP")
			if s.onChange != nil {
				s.onChange()
			}
		case <-t.C:
			s.mu.Lock()
			same := s.stamp == users.StatStamp(s.cfg.UsersFile)
			setSame := s.setStamp == users.StatStamp(s.cfg.SettingsFile)
			s.mu.Unlock()
			if !setSame {
				if err := s.ReloadSettings(); err != nil {
					s.mu.Lock()
					s.setStamp = users.StatStamp(s.cfg.SettingsFile)
					s.mu.Unlock()
					s.log.Error("settings reload failed, keeping the previous settings", "err", err)
				}
			}
			if !same {
				s.reloadLogged("file changed")
				if s.onChange != nil {
					s.onChange()
				}
			}
		}
	}
}

func (s *Server) reloadLogged(why string) {
	if err := s.Reload(); err != nil {
		// remember the stamp so a broken file is reported once, not every poll
		s.mu.Lock()
		s.stamp = users.StatStamp(s.cfg.UsersFile)
		s.mu.Unlock()
		s.log.Error("users reload failed, keeping the previous users", "why", why, "err", err)
	}
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// HTTPServer returns an http.Server with deadlines set.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Addr: s.cfg.Listen, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8 << 10,
	}
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.cfg.TrustProxy.On() {
		if a, err := netip.ParseAddr(host); err == nil && a.Unmap().IsLoopback() {
			if s.cfg.TrustProxy.Cloudflare() {
				if p, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
					return p.Unmap().String()
				}
			}
			// the proxy appends the address it saw; the rightmost entry is the one we can trust
			parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			if p, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
				return p.Unmap().String()
			}
		}
	}
	return host
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.lim.allow(ip) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	path, route := r.URL.Path, ""
	for _, rt := range []string{"report", "asn"} {
		if p, ok := strings.CutSuffix(path, "/"+rt); ok {
			path, route = p, rt
			break
		}
	}
	want := http.MethodPost
	switch route {
	case "":
		want = ""
	case "asn":
		want = http.MethodGet
	}
	if want == "" && r.Method != http.MethodGet && r.Method != http.MethodHead || want != "" && r.Method != want {
		s.decoyPage(w)
		return
	}
	token, ok := s.matchPath(path)
	if !ok || route == "report" && !s.cfg.Reports {
		s.decoyPage(w)
		return
	}
	u := s.users.Load().Lookup(token)
	if u == nil || !u.Enabled {
		s.decoyPage(w)
		return
	}
	switch route {
	case "report":
		s.handleReport(w, r, u, ip)
	case "asn":
		s.handleASN(w, u, ip)
	default:
		s.respond(w, r, u, ip)
	}
}

func (s *Server) matchPath(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "/"+s.cfg.BasePath+"/")
	if !ok || len(rest) < 22 || len(rest) > 128 {
		return "", false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	return rest, true
}

func (s *Server) decoyPage(w http.ResponseWriter) {
	lo, hi := s.cfg.Decoy.MinDelayMS, s.cfg.Decoy.MaxDelayMS
	d := lo
	if hi > lo {
		d += rand.IntN(hi - lo + 1)
	}
	if d > 0 {
		s.sleep(time.Duration(d) * time.Millisecond)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(s.decoy)))
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(s.decoy)
}

// lines returns the user's share lines: the ones added by hand first, then each attached inbound's, without duplicates.
func lines(u *users.User) []subs.HStunLine {
	var out []subs.HStunLine
	seen := map[string]bool{}
	add := func(h users.HLine) {
		if h.Line != "" && !seen[h.Line] {
			seen[h.Line] = true
			out = append(out, subs.HStunLine{Name: h.Name, Line: h.Line})
		}
	}
	for _, h := range u.HStun {
		add(h)
	}
	for _, a := range u.Attach {
		for _, h := range a.Lines {
			add(h)
		}
	}
	return out
}

func (s *Server) respond(w http.ResponseWriter, r *http.Request, u *users.User, ip string) {
	format := r.URL.Query().Get("format")
	switch format {
	case "", "base64", "plain", "json":
	default:
		http.Error(w, "unknown format", http.StatusBadRequest)
		return
	}
	hl := lines(u)
	var texts []string
	for _, h := range hl {
		texts = append(texts, h.Line)
	}
	if len(hl) == 0 {
		s.log.Warn("the user has no lines yet (nothing attached, or the exits were not reached)", "user", u.Name)
	}
	var body []byte
	ctype := "text/plain; charset=utf-8"
	switch format {
	case "json":
		body, _ = subs.JSON(hl)
		ctype = "application/json; charset=utf-8"
	case "plain":
		body = subs.Plain(texts)
	default:
		body = subs.Encode(texts)
	}
	live := s.live.Load()
	s.headers(w, u, live)
	if live.Announce != "" {
		text := announceFor(live.Announce, live.AnnounceLang, r.Header.Get("Accept-Language"))
		if len(live.AnnounceLang) > 0 {
			w.Header().Add("Vary", "Accept-Language")
		}
		// base64 keeps any language and the header ASCII; Hiddify and PTunnel read the same "base64:" form
		w.Header().Set("Announce", "base64:"+base64.StdEncoding.EncodeToString([]byte(text)))
		if live.AnnounceURL != "" {
			w.Header().Set("Announce-Url", live.AnnounceURL)
		}
	}
	if s.cfg.Reports {
		w.Header().Set("PTunnel-Report", "1") // this server takes diagnostics reports at <url>/report
	}
	if len(live.Mirrors) > 0 {
		// the same path and token on every other public base; the header is never logged (it holds the token)
		var m []string
		for _, b := range live.Mirrors {
			m = append(m, strings.TrimRight(b, "/")+"/"+s.cfg.BasePath+"/"+u.Token)
		}
		w.Header().Set("PTunnel-Mirrors", strings.Join(m, ", "))
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
	s.log.Info("served", "user", u.Name, "ip", ip, "format", format, "lines", len(hl))
}

func safeHeader(v string) bool {
	return v != "" && len(v) <= 2048 && !strings.ContainsAny(v, "\r\n\x00")
}

// UserInfo is the value of Subscription-Userinfo for a user: the bytes used in the current period over all attached inbounds,
// the one total quota and the expiry. It is empty when there is nothing to say.
func UserInfo(u *users.User) string {
	up, down := u.UsedBytes()
	if up == 0 && down == 0 && u.Total == 0 && u.Expire == 0 {
		return ""
	}
	v := fmt.Sprintf("upload=%d; download=%d", up, down)
	if u.Total > 0 {
		v += fmt.Sprintf("; total=%d", u.Total)
	}
	if u.Expire > 0 {
		v += fmt.Sprintf("; expire=%d", u.Expire)
	}
	return v
}

func (s *Server) headers(w http.ResponseWriter, u *users.User, live *config.Config) {
	h := w.Header()
	if v := UserInfo(u); v != "" {
		h.Set("Subscription-Userinfo", v)
	}
	iv := u.Interval
	if iv < 1 {
		iv = live.DefaultPeriod
	}
	h.Set("Profile-Update-Interval", strconv.Itoa(iv))
	title := u.Title
	if title == "" {
		title = live.DefaultTitle
	}
	if safeHeader(title) {
		h.Set("Profile-Title", subs.TitleHeader(title))
	}
	h.Set("Content-Disposition", subs.ContentDisposition(title))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
}
