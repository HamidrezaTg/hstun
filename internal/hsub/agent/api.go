package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Version is set by the binary.
var Version = "dev"

// API is the agent's HTTP handler.
type API struct {
	Ctl   *Ctl
	Log   *slog.Logger
	token [32]byte
	allow []*net.IPNet
	fails *failLimiter
	start time.Time
}

// NewAPI builds the handler. token is the bearer token; allow may be empty.
func NewAPI(ctl *Ctl, log *slog.Logger, token string, allow []string) (*API, error) {
	a := &API{Ctl: ctl, Log: log, token: sha256.Sum256([]byte(token)), fails: newFailLimiter(10, time.Minute), start: time.Now()}
	for _, s := range allow {
		n, err := parseAllow(s)
		if err != nil {
			return nil, err
		}
		a.allow = append(a.allow, n)
	}
	return a, nil
}

// failLimiter counts failed logins per address.
type failLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	m      map[string][]time.Time
}

func newFailLimiter(max int, w time.Duration) *failLimiter {
	return &failLimiter{max: max, window: w, m: map[string][]time.Time{}}
}

func (f *failLimiter) blocked(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prune(ip)
	return len(f.m[ip]) >= f.max
}

func (f *failLimiter) fail(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prune(ip)
	f.m[ip] = append(f.m[ip], time.Now())
	if len(f.m) > 10000 {
		for k := range f.m {
			f.prune(k)
			if len(f.m[k]) == 0 {
				delete(f.m, k)
			}
		}
	}
}

func (f *failLimiter) prune(ip string) {
	cut := time.Now().Add(-f.window)
	l := f.m[ip]
	i := 0
	for i < len(l) && l[i].Before(cut) {
		i++
	}
	f.m[ip] = l[i:]
}

func remoteIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (a *API) allowed(ip string) bool {
	if len(a.allow) == 0 {
		return true
	}
	p := net.ParseIP(ip)
	for _, n := range a.allow {
		if p != nil && n.Contains(p) {
			return true
		}
	}
	return false
}

func (a *API) decoy(w http.ResponseWriter) {
	time.Sleep(time.Duration(20+rand.IntN(180)) * time.Millisecond)
	http.NotFound(w, nil)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	var br *BadRequestError
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.As(err, &br):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": br.Msg})
	default:
		a.Log.Warn("request failed", "err", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
}

func readBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 64<<10+1))
	if err != nil {
		return bad("could not read the body")
	}
	if len(b) > 64<<10 {
		return bad("the body is too large")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return bad("the body is not valid JSON for this call")
	}
	return nil
}

// Handler returns the routes. Every request without the right token and an allowed source gets the same 404 page.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", a.info)
	mux.HandleFunc("GET /v1/inbounds", a.inbounds)
	mux.HandleFunc("GET /v1/inbounds/{id}/users", a.users)
	mux.HandleFunc("POST /v1/inbounds/{id}/users", a.addUser)
	mux.HandleFunc("PATCH /v1/inbounds/{id}/users/{name}", a.patchUser)
	mux.HandleFunc("DELETE /v1/inbounds/{id}/users/{name}", a.revokeUser)
	mux.HandleFunc("GET /v1/inbounds/{id}/users/{name}/lines", a.lines)
	mux.HandleFunc("GET /v1/inbounds/{id}/paths", a.paths)
	mux.HandleFunc("POST /v1/inbounds/{id}/paths", a.addPath)
	mux.HandleFunc("POST /v1/inbounds/{id}/paths/reset", a.resetPaths)
	mux.HandleFunc("DELETE /v1/inbounds/{id}/paths/{pid}", a.removePath)
	mux.HandleFunc("GET /v1/inbounds/{id}/sessions", a.sessions)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := remoteIP(r)
		if !a.allowed(ip) || a.fails.blocked(ip) {
			a.decoy(w)
			return
		}
		got := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || subtle.ConstantTimeCompare(got[:], a.token[:]) != 1 {
			a.fails.fail(ip)
			a.decoy(w)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10+1)
		ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *API) info(w http.ResponseWriter, r *http.Request) {
	host, _ := os.Hostname()
	writeJSON(w, 200, map[string]any{"agent": Version, "host": host, "time": time.Now().Unix(), "uptime": int64(time.Since(a.start).Seconds())})
}

func (a *API) inbounds(w http.ResponseWriter, r *http.Request) {
	in, err := a.Ctl.Inbounds(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"inbounds": in})
}

func (a *API) users(w http.ResponseWriter, r *http.Request) {
	u, err := a.Ctl.Users(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"users": u})
}

func (a *API) addUser(w http.ResponseWriter, r *http.Request) {
	var n NewUser
	if err := readBody(r, &n); err != nil {
		a.fail(w, err)
		return
	}
	u, err := a.Ctl.AddUser(r.Context(), r.PathValue("id"), n)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.Log.Info("user added", "inbound", r.PathValue("id"), "user", n.Name)
	writeJSON(w, 200, u)
}

func (a *API) patchUser(w http.ResponseWriter, r *http.Request) {
	var p UserPatch
	if err := readBody(r, &p); err != nil {
		a.fail(w, err)
		return
	}
	u, err := a.Ctl.PatchUser(r.Context(), r.PathValue("id"), r.PathValue("name"), p)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.Log.Info("user changed", "inbound", r.PathValue("id"), "user", r.PathValue("name"))
	writeJSON(w, 200, u)
}

func (a *API) revokeUser(w http.ResponseWriter, r *http.Request) {
	if err := a.Ctl.RevokeUser(r.Context(), r.PathValue("id"), r.PathValue("name")); err != nil {
		a.fail(w, err)
		return
	}
	a.Log.Info("user revoked", "inbound", r.PathValue("id"), "user", r.PathValue("name"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) lines(w http.ResponseWriter, r *http.Request) {
	var paths []string
	if p := r.URL.Query().Get("path"); p != "" {
		paths = strings.Split(p, ",")
	}
	l, err := a.Ctl.UserLines(r.Context(), r.PathValue("id"), r.PathValue("name"), paths, r.URL.Query().Get("label"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, l)
}

func (a *API) paths(w http.ResponseWriter, r *http.Request) {
	p, err := a.Ctl.Paths(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"paths": p})
}

func (a *API) addPath(w http.ResponseWriter, r *http.Request) {
	var n NewPath
	if err := readBody(r, &n); err != nil {
		a.fail(w, err)
		return
	}
	p, err := a.Ctl.AddPath(r.Context(), r.PathValue("id"), n)
	if err != nil {
		a.fail(w, err)
		return
	}
	a.Log.Info("path added", "inbound", r.PathValue("id"), "path", n.ID)
	writeJSON(w, 200, map[string]any{"paths": p})
}

func (a *API) removePath(w http.ResponseWriter, r *http.Request) {
	p, err := a.Ctl.RemovePath(r.Context(), r.PathValue("id"), r.PathValue("pid"))
	if err != nil {
		a.fail(w, err)
		return
	}
	a.Log.Info("path removed", "inbound", r.PathValue("id"), "path", r.PathValue("pid"))
	writeJSON(w, 200, map[string]any{"paths": p})
}

func (a *API) resetPaths(w http.ResponseWriter, r *http.Request) {
	p, err := a.Ctl.ResetPaths(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"paths": p})
}

func (a *API) sessions(w http.ResponseWriter, r *http.Request) {
	s, err := a.Ctl.Sessions(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sessions": s})
}

// Serve listens with TLS (the agent's own certificate) until ctx ends.
func Serve(ctx context.Context, c *Config, log *slog.Logger) error {
	tok, err := ReadToken(c.TokenFile)
	if err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return err
	}
	ctl := NewCtl()
	ctl.Etc, ctl.CtlBin = c.EtcDir, c.CtlBin
	api, err := NewAPI(ctl, log, tok, c.Allow)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           api.Handler(),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ServeTLS(ln, "", "") }()
	log.Info("hstun node agent listening", "version", Version, "listen", c.Listen, "etc", c.EtcDir)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
