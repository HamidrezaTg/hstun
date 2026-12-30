// Package panel is the hsub control side: it talks to the node agents and keeps the exits in step with what the users file says.
package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hstun/internal/hsub/agent"
	"hstun/internal/hsub/users"
)

// NodeAPI is what the reconciler needs from one node. The real one is an HTTPS client of the agent; tests use a fake.
type NodeAPI interface {
	Inbounds(ctx context.Context) ([]agent.Inbound, error)
	Users(ctx context.Context, inbound string) ([]agent.User, error)
	AddUser(ctx context.Context, inbound string, n agent.NewUser) (agent.User, error)
	PatchUser(ctx context.Context, inbound, name string, p agent.UserPatch) (agent.User, error)
	Revoke(ctx context.Context, inbound, name string) error
	Lines(ctx context.Context, inbound, name string, paths []string, label string) (agent.Lines, error)
	Paths(ctx context.Context, inbound string) ([]agent.Path, error)
	AddPath(ctx context.Context, inbound string, p agent.NewPath) ([]agent.Path, error)
	RemovePath(ctx context.Context, inbound, id string) ([]agent.Path, error)
	Sessions(ctx context.Context, inbound string) ([]agent.Session, error)
	Info(ctx context.Context) (Info, error)
}

// Info is /v1/info.
type Info struct {
	Agent  string `json:"agent"`
	Host   string `json:"host"`
	Time   int64  `json:"time"`
	Uptime int64  `json:"uptime"`
}

// maxAnswer is the largest answer read from an agent (4 MiB); maxItems caps every list in one.
const (
	maxAnswer = 4 << 20
	maxItems  = 20000
)

func tooMany(n int) error {
	if n > maxItems {
		return errors.New("the agent's list is too long")
	}
	return nil
}

// ErrNotFound is an inbound, user or path the agent does not know.
var ErrNotFound = agent.ErrNotFound

// RejectedError is an argument the agent refused (HTTP 400).
type RejectedError struct{ Msg string }

func (e *RejectedError) Error() string { return e.Msg }

// HTTPNode talks to an agent over HTTPS with its pinned certificate.
type HTTPNode struct {
	base  string
	token string
	hc    *http.Client
}

// NewHTTPNode returns a client for a node of the users file.
func NewHTTPNode(n users.Node) *HTTPNode {
	return &HTTPNode{base: "https://" + n.Addr, token: n.Token, hc: agent.PinnedClient(n.SPKI, 110*time.Second)}
}

func (h *HTTPNode) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.hc.Do(req)
	if err != nil {
		return fmt.Errorf("agent unreachable: %w", scrub(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return err
	}
	if len(b) > maxAnswer {
		return errors.New("the agent's answer is too large")
	}
	if resp.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		switch resp.StatusCode {
		case 404:
			if e.Error == "" {
				return errors.New("agent refused the token or the address (HTTP 404)")
			}
			return ErrNotFound
		case 400:
			return &RejectedError{e.Error}
		}
		if e.Error == "" {
			e.Error = "HTTP " + resp.Status
		}
		return errors.New(e.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// scrub drops the URL from a transport error, so an address does not travel into logs and pages twice.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func esc(s string) string { return url.PathEscape(s) }

func (h *HTTPNode) Info(ctx context.Context) (Info, error) {
	var i Info
	return i, h.do(ctx, "GET", "/v1/info", nil, &i)
}

func (h *HTTPNode) Inbounds(ctx context.Context) ([]agent.Inbound, error) {
	var o struct {
		Inbounds []agent.Inbound `json:"inbounds"`
	}
	err := h.do(ctx, "GET", "/v1/inbounds", nil, &o)
	if err == nil {
		err = tooMany(len(o.Inbounds))
	}
	return o.Inbounds, err
}

func (h *HTTPNode) Users(ctx context.Context, in string) ([]agent.User, error) {
	var o struct {
		Users []agent.User `json:"users"`
	}
	err := h.do(ctx, "GET", "/v1/inbounds/"+esc(in)+"/users", nil, &o)
	if err == nil {
		err = tooMany(len(o.Users))
	}
	return o.Users, err
}

func (h *HTTPNode) AddUser(ctx context.Context, in string, n agent.NewUser) (agent.User, error) {
	var u agent.User
	return u, h.do(ctx, "POST", "/v1/inbounds/"+esc(in)+"/users", n, &u)
}

func (h *HTTPNode) PatchUser(ctx context.Context, in, name string, p agent.UserPatch) (agent.User, error) {
	var u agent.User
	return u, h.do(ctx, "PATCH", "/v1/inbounds/"+esc(in)+"/users/"+esc(name), p, &u)
}

func (h *HTTPNode) Revoke(ctx context.Context, in, name string) error {
	return h.do(ctx, "DELETE", "/v1/inbounds/"+esc(in)+"/users/"+esc(name), nil, nil)
}

func (h *HTTPNode) Lines(ctx context.Context, in, name string, paths []string, label string) (agent.Lines, error) {
	q := url.Values{}
	if len(paths) > 0 {
		q.Set("path", strings.Join(paths, ","))
	}
	if label != "" {
		q.Set("label", label)
	}
	p := "/v1/inbounds/" + esc(in) + "/users/" + esc(name) + "/lines"
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var l agent.Lines
	return l, h.do(ctx, "GET", p, nil, &l)
}

type pathsDoc struct {
	Paths []agent.Path `json:"paths"`
}

func (h *HTTPNode) Paths(ctx context.Context, in string) ([]agent.Path, error) {
	var o pathsDoc
	return o.Paths, h.do(ctx, "GET", "/v1/inbounds/"+esc(in)+"/paths", nil, &o)
}

func (h *HTTPNode) AddPath(ctx context.Context, in string, p agent.NewPath) ([]agent.Path, error) {
	var o pathsDoc
	return o.Paths, h.do(ctx, "POST", "/v1/inbounds/"+esc(in)+"/paths", p, &o)
}

func (h *HTTPNode) RemovePath(ctx context.Context, in, id string) ([]agent.Path, error) {
	var o pathsDoc
	return o.Paths, h.do(ctx, "DELETE", "/v1/inbounds/"+esc(in)+"/paths/"+esc(id), nil, &o)
}

func (h *HTTPNode) Sessions(ctx context.Context, in string) ([]agent.Session, error) {
	var o struct {
		Sessions []agent.Session `json:"sessions"`
	}
	err := h.do(ctx, "GET", "/v1/inbounds/"+esc(in)+"/sessions", nil, &o)
	if err == nil {
		err = tooMany(len(o.Sessions))
	}
	return o.Sessions, err
}

// ParseNodeJoin turns a join string into a Node of the users file (name given by the operator).
func ParseNodeJoin(name, join string) (users.Node, error) {
	j, err := agent.ParseJoin(join)
	if err != nil {
		return users.Node{}, err
	}
	if !users.ValidNodeName(name) {
		return users.Node{}, errors.New("a node name is 1-24 letters, digits, underscore or dash")
	}
	return users.Node{Name: name, Addr: j.Addr, Token: j.Token, SPKI: j.SPKI, Added: time.Now().UTC(), Enabled: true}, nil
}
