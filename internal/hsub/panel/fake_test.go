package panel

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"hstun/internal/hsub/agent"
)

// fakeNode is an in-memory agent: the same rules as the real one, as far as the reconciler depends on them.
type fakeNode struct {
	onUsers  func() // called when the panel reads the users of an inbound, after the data was taken
	mu       sync.Mutex
	down     error
	inbounds map[string]*fakeInbound
	calls    []string
	nextID   int
}

type fakeInbound struct {
	users      []agent.User
	paths      []agent.Path
	noCounting bool   // byte counting is off on this exit
	onUsers    func() // called when the panel reads the users (to change the file in the middle of a pass)
	usageErr   error  // the users of this inbound cannot be read
}

func newFakeNode(inbounds ...string) *fakeNode {
	n := &fakeNode{inbounds: map[string]*fakeInbound{}}
	for _, id := range inbounds {
		n.inbounds[id] = &fakeInbound{paths: []agent.Path{{ID: "p1", Address: "x.example.org:443", TLS: "system", Carriers: []string{"ws"}, Label: "L"}}}
	}
	return n
}

func (n *fakeNode) rec(format string, a ...any) { n.calls = append(n.calls, fmt.Sprintf(format, a...)) }

func (n *fakeNode) count(prefix string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	c := 0
	for _, x := range n.calls {
		if strings.HasPrefix(x, prefix) {
			c++
		}
	}
	return c
}

func (n *fakeNode) in(id string) (*fakeInbound, error) {
	if n.down != nil {
		return nil, n.down
	}
	i := n.inbounds[id]
	if i == nil {
		return nil, ErrNotFound
	}
	return i, nil
}

func (n *fakeNode) Info(context.Context) (Info, error) {
	return Info{Agent: "test", Host: "fake", Time: time.Now().Unix()}, n.down
}

func (n *fakeNode) Inbounds(context.Context) ([]agent.Inbound, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.down != nil {
		return nil, n.down
	}
	var out []agent.Inbound
	for id, i := range n.inbounds {
		out = append(out, agent.Inbound{ID: id, Role: "exit", Healthy: true, Paths: i.paths, Counting: !i.noCounting})
	}
	return out, nil
}

func (n *fakeNode) Users(_ context.Context, id string) ([]agent.User, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.in(id)
	if err != nil {
		return nil, err
	}
	if i.usageErr != nil {
		return nil, i.usageErr
	}
	out := append([]agent.User(nil), i.users...)
	for j := range out {
		out[j].Usage = !i.noCounting
	}
	if n.onUsers != nil {
		hook := n.onUsers
		n.mu.Unlock()
		hook()
		n.mu.Lock()
	}
	return out, nil
}

func (n *fakeNode) AddUser(_ context.Context, id string, nu agent.NewUser) (agent.User, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.in(id)
	if err != nil {
		return agent.User{}, err
	}
	n.rec("add %s %s exp=%s", id, nu.Name, nu.Expires)
	for j := range i.users {
		if i.users[j].Name == nu.Name && i.users[j].State == "active" {
			return i.users[j], nil
		}
	}
	n.nextID++
	exp := "never"
	if nu.Expires != "" && nu.Expires != "never" {
		exp = nu.Expires + "T00:00:00Z"
	}
	u := agent.User{ID: fmt.Sprintf("k%011d", n.nextID), Name: nu.Name, Expires: exp, Mbit: nu.Mbit, State: "active"}
	i.users = append(i.users, u)
	return u, nil
}

func (n *fakeNode) PatchUser(_ context.Context, id, name string, p agent.UserPatch) (agent.User, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.in(id)
	if err != nil {
		return agent.User{}, err
	}
	for j := range i.users {
		u := &i.users[j]
		if u.Name != name || u.State != "active" {
			continue
		}
		if p.Quota != nil {
			u.Quota = *p.Quota
			n.rec("quota %s %s %d", id, name, *p.Quota)
		}
		if p.Reset != nil {
			u.Reset = *p.Reset
		}
		if p.Expires != nil {
			if *p.Expires == "never" {
				u.Expires = "never"
			} else {
				u.Expires = *p.Expires + "T00:00:00Z"
			}
			n.rec("expires %s %s %s", id, name, *p.Expires)
		}
		if p.ResetUsage {
			u.Up, u.Down = 0, 0
			n.rec("reset-usage %s %s", id, name)
		}
		u.OverQuota = u.Quota > 0 && u.Up+u.Down >= u.Quota
		return *u, nil
	}
	return agent.User{}, ErrNotFound
}

func (n *fakeNode) Revoke(_ context.Context, id, name string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.in(id)
	if err != nil {
		return err
	}
	n.rec("revoke %s %s", id, name)
	for j := range i.users {
		if i.users[j].Name == name && i.users[j].State == "active" {
			i.users[j].State = "revoked"
			return nil
		}
	}
	return nil
}

func (n *fakeNode) Lines(_ context.Context, id, name string, paths []string, label string) (agent.Lines, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.in(id)
	if err != nil {
		return agent.Lines{}, err
	}
	n.rec("lines %s %s label=%s paths=%s", id, name, label, strings.Join(paths, ","))
	var key string
	for _, u := range i.users {
		if u.Name == name && u.State == "active" {
			key = u.ID
		}
	}
	if key == "" {
		return agent.Lines{}, errors.New("no active user")
	}
	body := base64.StdEncoding.EncodeToString([]byte("server=x.example.org:443\nsecret=" + key + "\n"))
	return agent.Lines{Private: true, User: name, Exit: label, Lines: []agent.LineItem{
		{Name: label + " · ws", Path: "p1", Carrier: "ws", Server: "x.example.org:443", Line: "hstun://" + body + "#" + label},
	}}, nil
}

func (n *fakeNode) Paths(context.Context, string) ([]agent.Path, error) { return nil, nil }
func (n *fakeNode) AddPath(context.Context, string, agent.NewPath) ([]agent.Path, error) {
	return nil, nil
}
func (n *fakeNode) RemovePath(context.Context, string, string) ([]agent.Path, error) { return nil, nil }
func (n *fakeNode) Sessions(context.Context, string) ([]agent.Session, error)        { return nil, nil }

// setUsage sets what the exit counted for a key.
func (n *fakeNode) setUsage(id, name string, up, down int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for j := range n.inbounds[id].users {
		u := &n.inbounds[id].users[j]
		if u.Name == name && u.State == "active" {
			u.Up, u.Down = up, down
			u.OverQuota = u.Quota > 0 && u.Up+u.Down >= u.Quota
		}
	}
}

func (n *fakeNode) key(id, name string) *agent.User {
	n.mu.Lock()
	defer n.mu.Unlock()
	for j := range n.inbounds[id].users {
		u := &n.inbounds[id].users[j]
		if u.Name == name && u.State == "active" {
			c := *u
			return &c
		}
	}
	return nil
}

func agentNew(name, exp string) agent.NewUser { return agent.NewUser{Name: name, Expires: exp} }

func agentPatch(q *int64, reset *string) agent.UserPatch {
	return agent.UserPatch{Quota: q, Reset: reset}
}

func (n *fakeNode) keyID(id, name string) string {
	if k := n.key(id, name); k != nil {
		return k.ID
	}
	return ""
}
