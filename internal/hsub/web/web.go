package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"hstun/internal/hsub/config"
	"hstun/internal/hsub/panel"
	"hstun/internal/hsub/users"
)

//go:embed assets/*
var assets embed.FS

// Options are what the panel needs from the rest of hsub.
type Options struct {
	Cfg        *config.Config                 // the config file as loaded
	Settings   func() *config.Config          // the config with the settings made in the panel on top
	OnSettings func() error                   // called after the settings file was written
	Rec        *panel.Reconciler              // node states, clients and "do a pass now"
	Log        *slog.Logger                   //
	Version    string                         //
	Now        func() time.Time               // test hook
	Sleep      func(time.Duration)            // test hook
	Node       func(users.Node) panel.NodeAPI // test hook: the client of a node
}

// Web is the panel.
type Web struct {
	o     Options
	cfg   *config.Config
	base  string
	now   func() time.Time
	sleep func(time.Duration)

	mu       sync.Mutex
	sessions map[string]*session
	logins   map[string][]time.Time // login attempts per address
	global   []time.Time            // login attempts of everybody
	auditMu  sync.Mutex

	amu    sync.Mutex // guards authAt and authUp
	authAt time.Time
	authUp time.Time
}

// New builds the panel.
func New(o Options) (*Web, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	w := &Web{o: o, cfg: o.Cfg, base: "/" + o.Cfg.Panel.BasePath + "/", now: o.Now, sleep: o.Sleep,
		sessions: map[string]*session{}, logins: map[string][]time.Time{}}
	if w.now == nil {
		w.now = time.Now
	}
	if w.sleep == nil {
		w.sleep = time.Sleep
	}
	if o.Settings == nil {
		o.Settings = func() *config.Config { return o.Cfg }
		w.o.Settings = o.Settings
	}
	return w, nil
}

// HTTPServer returns the server for the panel's listener, with deadlines.
func (w *Web) HTTPServer() *http.Server {
	return &http.Server{
		Addr: w.cfg.Panel.Listen, Handler: w.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
}

func (w *Web) node(n users.Node) panel.NodeAPI {
	if w.o.Node != nil {
		return w.o.Node(n)
	}
	return w.o.Rec.Node(n)
}

// ---- routing ----

// Handler returns the routes. Everything outside the secret prefix is the plain 404 page.
func (w *Web) Handler() http.Handler {
	api := http.NewServeMux()
	w.routes(api)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h := rw.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		rest, ok := strings.CutPrefix(r.URL.Path, w.base)
		if !ok {
			if r.URL.Path == strings.TrimSuffix(w.base, "/") {
				http.Redirect(rw, r, w.base, http.StatusFound)
				return
			}
			w.notFound(rw)
			return
		}
		switch {
		case rest == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			w.asset(rw, "index.html", "text/html; charset=utf-8")
		case rest == "app.js":
			w.asset(rw, "app.js", "text/javascript; charset=utf-8")
		case rest == "style.css":
			w.asset(rw, "style.css", "text/css; charset=utf-8")
		case strings.HasPrefix(rest, "api/"):
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/" + strings.TrimPrefix(rest, "api/")
			api.ServeHTTP(rw, r2)
		default:
			w.notFound(rw)
		}
	})
}

func (w *Web) notFound(rw http.ResponseWriter) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(rw, "<!DOCTYPE html>\n<html><head><meta charset=\"utf-8\"><title>404 Not Found</title></head>\n<body><h1>Not Found</h1><p>The requested URL was not found on this server.</p></body></html>\n")
}

func (w *Web) asset(rw http.ResponseWriter, name, ctype string) {
	b, err := assets.ReadFile("assets/" + name)
	if err != nil {
		w.notFound(rw)
		return
	}
	rw.Header().Set("Content-Type", ctype)
	rw.Header().Set("Cache-Control", "no-cache")
	_, _ = rw.Write(b)
}

type apiError struct {
	Code int
	Msg  string
}

func (e *apiError) Error() string { return e.Msg }

func badReq(msg string) error    { return &apiError{http.StatusBadRequest, msg} }
func notFoundErr(m string) error { return &apiError{http.StatusNotFound, m} }
func conflict(msg string) error  { return &apiError{http.StatusConflict, msg} }

type handler func(r *http.Request, s *session) (any, error)

func (w *Web) routes(mux *http.ServeMux) {
	open := func(h handler) http.HandlerFunc { return w.wrap(h, false) }
	authed := func(h handler) http.HandlerFunc { return w.wrap(h, true) }
	mux.HandleFunc("POST /login", w.login)
	mux.HandleFunc("POST /logout", authed(w.logout))
	mux.HandleFunc("GET /me", open(w.me))
	mux.HandleFunc("POST /password", authed(w.password))

	mux.HandleFunc("GET /dashboard", authed(w.dashboard))
	mux.HandleFunc("GET /nodes", authed(w.nodes))
	mux.HandleFunc("POST /nodes", authed(w.nodeAdd))
	mux.HandleFunc("PUT /nodes/{name}", authed(w.nodeSet))
	mux.HandleFunc("DELETE /nodes/{name}", authed(w.nodeRemove))
	mux.HandleFunc("GET /inbounds", authed(w.inbounds))
	mux.HandleFunc("GET /inbounds/{node}/{id}/sessions", authed(w.inboundSessions))
	mux.HandleFunc("POST /inbounds/{node}/{id}/paths", authed(w.pathAdd))
	mux.HandleFunc("DELETE /inbounds/{node}/{id}/paths/{pid}", authed(w.pathRemove))

	mux.HandleFunc("GET /users", authed(w.userList))
	mux.HandleFunc("POST /users", authed(w.userCreate))
	mux.HandleFunc("GET /users/{name}", authed(w.userGet))
	mux.HandleFunc("PUT /users/{name}", authed(w.userUpdate))
	mux.HandleFunc("DELETE /users/{name}", authed(w.userDelete))
	mux.HandleFunc("POST /users/{name}/rotate-token", authed(w.userRotate))
	mux.HandleFunc("POST /users/{name}/reset-usage", authed(w.userResetUsage))
	mux.HandleFunc("GET /users/{name}/qr.svg", w.wrapRaw(w.userQR))

	mux.HandleFunc("GET /settings", authed(w.settingsGet))
	mux.HandleFunc("PUT /settings", authed(w.settingsPut))
	mux.HandleFunc("GET /audit", authed(w.auditGet))
	mux.HandleFunc("GET /reports", authed(w.reportsGet))
	mux.HandleFunc("GET /backup", w.wrapRaw(w.backup))
	mux.HandleFunc("POST /restore", authed(w.restore))
}

func writeJSON(rw http.ResponseWriter, code int, v any) {
	rw.Header().Set("Content-Type", "application/json; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(code)
	_ = json.NewEncoder(rw).Encode(v)
}

// wrap turns a handler into an http handler: session check, CSRF check for changes, JSON in and out, error mapping.
func (w *Web) wrap(h handler, needAuth bool) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		s := w.session(r)
		if needAuth {
			if s == nil {
				w.sleep(50 * time.Millisecond)
				writeJSON(rw, http.StatusUnauthorized, map[string]string{"error": "login required"})
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.csrf)) != 1 {
					writeJSON(rw, http.StatusForbidden, map[string]string{"error": "bad CSRF token: reload the page"})
					return
				}
			}
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<20)
		v, err := h(r, s)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				writeJSON(rw, ae.Code, map[string]string{"error": ae.Msg})
				return
			}
			w.o.Log.Warn("panel request failed", "path", r.URL.Path, "err", err)
			writeJSON(rw, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if v == nil {
			v = map[string]bool{"ok": true}
		}
		writeJSON(rw, http.StatusOK, v)
	}
}

// wrapRaw is for downloads and images: GET only, session required, no CSRF (it changes nothing).
func (w *Web) wrapRaw(h func(rw http.ResponseWriter, r *http.Request, s *session)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		s := w.session(r)
		if s == nil {
			w.sleep(50 * time.Millisecond)
			writeJSON(rw, http.StatusUnauthorized, map[string]string{"error": "login required"})
			return
		}
		h(rw, r, s)
	}
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badReq("the request is not valid JSON for this call")
	}
	return nil
}

// ---- sessions ----

const cookieName = "hsub_session"

func (w *Web) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if w.cfg.Panel.TrustProxy.On() {
		if a, err := netip.ParseAddr(host); err == nil && a.Unmap().IsLoopback() {
			if w.cfg.Panel.TrustProxy.Cloudflare() {
				if p, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
					return p.Unmap().String()
				}
			}
			parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			if p, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
				return p.Unmap().String()
			}
		}
	}
	return host
}

func (w *Web) secure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if w.cfg.Panel.TrustProxy.On() {
		if a, err := netip.ParseAddr(strings.Split(r.RemoteAddr, ":")[0]); err == nil && a.IsLoopback() || strings.HasPrefix(r.RemoteAddr, "[::1]") {
			return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
		}
	}
	return false
}

// maxSessionAge is how long a login lasts at most, however busy the page is.
const maxSessionAge = 7 * 24 * time.Hour

// session returns the logged-in session of the request. A request that carries the header X-Hsub-Background (the page's own refresh timer)
// does not extend the idle time, so an open tab does not keep a login alive for ever. A login made before the admin password last changed
// is not valid any more (a reset from the command line ends every web session).
func (w *Web) session(r *http.Request) *session {
	c, err := r.Cookie(cookieName)
	if err != nil || len(c.Value) < 20 {
		return nil
	}
	pwAt := w.authUpdated()
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.sessions[c.Value]
	if s == nil {
		return nil
	}
	now := w.now()
	if now.After(s.expires) || now.Sub(s.created) > maxSessionAge || s.created.Before(pwAt) {
		delete(w.sessions, c.Value)
		return nil
	}
	if r.Header.Get("X-Hsub-Background") == "" {
		s.expires = now.Add(time.Duration(w.cfg.Panel.SessionHours) * time.Hour) // idle timeout: every use extends it
	}
	return s
}

// authUpdated is when the admin password was last set (read from the auth file at most every 5 seconds).
func (w *Web) authUpdated() time.Time {
	w.amu.Lock()
	defer w.amu.Unlock()
	now := w.now()
	if now.Sub(w.authAt) < 5*time.Second && !w.authAt.IsZero() {
		return w.authUp
	}
	w.authAt = now
	if a, err := ReadAuth(w.cfg.Panel.AuthFile); err == nil {
		w.authUp = time.Unix(a.Updated, 0)
	}
	return w.authUp
}

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (w *Web) newSession(rw http.ResponseWriter, r *http.Request, user string) *session {
	now := w.now()
	s := &session{user: user, csrf: randToken(24), created: now, expires: now.Add(time.Duration(w.cfg.Panel.SessionHours) * time.Hour)}
	tok := randToken(32)
	w.mu.Lock()
	for k, v := range w.sessions {
		if now.After(v.expires) {
			delete(w.sessions, k)
		}
	}
	if len(w.sessions) >= 20 { // drop the one that ends first
		var oldK string
		var oldT time.Time
		for k, v := range w.sessions {
			if oldK == "" || v.expires.Before(oldT) {
				oldK, oldT = k, v.expires
			}
		}
		delete(w.sessions, oldK)
	}
	w.sessions[tok] = s
	w.mu.Unlock()
	http.SetCookie(rw, &http.Cookie{Name: cookieName, Value: tok, Path: w.base, HttpOnly: true, Secure: w.secure(r), SameSite: http.SameSiteStrictMode,
		MaxAge: w.cfg.Panel.SessionHours * 3600})
	return s
}

// dropSessions ends every session except keep (after a password change).
func (w *Web) dropSessions(keep *session) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, v := range w.sessions {
		if v != keep {
			delete(w.sessions, k)
		}
	}
}

// loginKey is the key an address is limited under: an IPv6 address counts as its /64 (a single host owns a whole /64 and can rotate in it).
func loginKey(ip string) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip
}

// allowLogin takes one attempt for the address: five per minute per address (per /64 for IPv6), and 60 per minute in all, so that many
// addresses together cannot try passwords without end.
func (w *Web) allowLogin(ip string) bool {
	key := loginKey(ip)
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	cut := now.Add(-time.Minute)
	prune := func(l []time.Time) []time.Time {
		i := 0
		for i < len(l) && l[i].Before(cut) {
			i++
		}
		return l[i:]
	}
	w.global = prune(w.global)
	l := prune(w.logins[key])
	if len(w.global) >= 60 || len(l) >= 5 {
		w.logins[key] = l
		return false
	}
	if len(w.logins) >= 5000 { // forget the entries that have nothing recent; if all are recent, forget the oldest one
		oldK, oldT := "", now
		for k, v := range w.logins {
			v = prune(v)
			if len(v) == 0 {
				delete(w.logins, k)
				continue
			}
			if v[len(v)-1].Before(oldT) {
				oldK, oldT = k, v[len(v)-1]
			}
		}
		if len(w.logins) >= 5000 && oldK != "" {
			delete(w.logins, oldK)
		}
	}
	w.logins[key] = append(l, now)
	w.global = append(w.global, now)
	return true
}

type loginBody struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (w *Web) login(rw http.ResponseWriter, r *http.Request) {
	ip := w.clientIP(r)
	var b loginBody
	r.Body = http.MaxBytesReader(rw, r.Body, 4<<10)
	if err := decode(r, &b); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if !w.allowLogin(ip) {
		rw.Header().Set("Retry-After", "60")
		writeJSON(rw, http.StatusTooManyRequests, map[string]string{"error": "too many attempts: wait a minute"})
		return
	}
	a, err := ReadAuth(w.cfg.Panel.AuthFile)
	ok := false
	if err == nil {
		ok = a.Check(b.User, b.Password)
	} else {
		// no account yet: still spend the time of a check, then refuse
		(&Auth{User: "-", Salt: "AAAAAAAAAAAAAAAAAAAAAA", Hash: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Iter: pbkdf2Iterations}).Check(b.User, b.Password)
		w.o.Log.Warn("panel login refused: no admin account (hstun-ctl panel web set-password)")
	}
	if !ok {
		w.sleep(300 * time.Millisecond)
		w.audit("-", ip, "login-failed", safeName(b.User), "")
		writeJSON(rw, http.StatusUnauthorized, map[string]string{"error": "wrong user name or password"})
		return
	}
	s := w.newSession(rw, r, a.User)
	w.audit(a.User, ip, "login", "", "")
	writeJSON(rw, http.StatusOK, map[string]any{"user": s.user, "csrf": s.csrf, "version": w.o.Version})
}

func (w *Web) logout(r *http.Request, s *session) (any, error) {
	if c, err := r.Cookie(cookieName); err == nil {
		w.mu.Lock()
		delete(w.sessions, c.Value)
		w.mu.Unlock()
	}
	w.audit(s.user, w.clientIP(r), "logout", "", "")
	return nil, nil
}

func (w *Web) me(r *http.Request, s *session) (any, error) {
	if s == nil {
		return map[string]any{"user": "", "version": w.o.Version}, nil
	}
	return map[string]any{"user": s.user, "csrf": s.csrf, "version": w.o.Version}, nil
}

type passwordBody struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

func (w *Web) password(r *http.Request, s *session) (any, error) {
	var b passwordBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if !w.allowLogin("pw|" + w.clientIP(r)) {
		return nil, &apiError{http.StatusTooManyRequests, "too many attempts: wait a minute"}
	}
	a, err := ReadAuth(w.cfg.Panel.AuthFile)
	if err != nil {
		return nil, err
	}
	if !a.Check(s.user, b.Current) {
		w.sleep(300 * time.Millisecond)
		return nil, &apiError{http.StatusForbidden, "the current password is wrong"}
	}
	na, err := NewAuth(a.User, b.New, w.now())
	if err != nil {
		return nil, badReq(err.Error())
	}
	if err := WriteAuth(w.cfg.Panel.AuthFile, na); err != nil {
		return nil, err
	}
	w.dropSessions(s)
	w.audit(s.user, w.clientIP(r), "password-changed", "", "")
	return nil, nil
}

// Close ends every session (used on shutdown).
func (w *Web) Close(ctx context.Context) {
	w.mu.Lock()
	w.sessions = map[string]*session{}
	w.mu.Unlock()
}

// safeName is what the audit log records of a user name typed at the login: the name if it looks like one, else "(not a name)", so a
// password typed into the wrong box never reaches the log.
func safeName(s string) string {
	if len(s) > 32 || checkUser(s) != nil {
		return "(not a name)"
	}
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return "(not a name)"
		}
	}
	return s
}
