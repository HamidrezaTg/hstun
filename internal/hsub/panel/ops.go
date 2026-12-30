package panel

import (
	"fmt"
	"strings"

	"hstun/internal/hsub/users"
)

// The operations below change the users file the way the CLI and the web panel both need. They only edit the file; the reconciler
// then makes the exits match.

// SetAttach makes want the user's attachments. An inbound that is no longer wanted is queued for revocation. A kept attachment keeps
// what the reconciler learned about it (its key, lines and usage) unless its chosen paths changed.
func SetAttach(f *users.File, u *users.User, want []users.Attach, now int64) {
	var out []users.Attach
	seen := map[string]bool{}
	for _, w := range want {
		k := w.Node + "/" + w.Inbound
		if seen[k] {
			continue
		}
		seen[k] = true
		f.DropRevoke(w.Node, w.Inbound, users.KeyName(u.Name))
		n := users.Attach{Node: w.Node, Inbound: w.Inbound, Paths: append([]string(nil), w.Paths...)}
		for _, old := range u.Attach {
			if old.Same(w) {
				n = old
				n.Paths = append([]string(nil), w.Paths...)
				break
			}
		}
		out = append(out, n)
	}
	for _, old := range u.Attach {
		if !seen[old.Node+"/"+old.Inbound] {
			f.AddRevoke(old.Node, old.Inbound, users.KeyName(u.Name), now)
		}
	}
	u.Attach = out
}

// RemoveUser deletes the user; its keys are queued for revocation unless keepKeys.
func RemoveUser(f *users.File, name string, keepKeys bool, now int64) error {
	for i := range f.Users {
		if f.Users[i].Name != name {
			continue
		}
		if !keepKeys {
			for _, a := range f.Users[i].Attach {
				f.AddRevoke(a.Node, a.Inbound, users.KeyName(name), now)
			}
		}
		f.Users = append(f.Users[:i], f.Users[i+1:]...)
		return nil
	}
	return fmt.Errorf("no user %s", name)
}

// RemoveNode deletes a node. Users that still have inbounds on it block that unless force (their attachments are then dropped without
// revoking the keys, as the node cannot be asked any more).
func RemoveNode(f *users.File, name string, force bool) error {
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
	if len(using) > 0 && !force {
		return fmt.Errorf("node %s is used by %s; detach them first, or force to drop the attachments without revoking their keys", name, strings.Join(using, ", "))
	}
	for i := range f.Users {
		var keep []users.Attach
		for _, a := range f.Users[i].Attach {
			if a.Node != name {
				keep = append(keep, a)
			}
		}
		f.Users[i].Attach = keep
	}
	var keepR []users.Revoke
	for _, r := range f.Revoke {
		if r.Node != name {
			keepR = append(keepR, r)
		}
	}
	f.Revoke = keepR
	f.Nodes = append(f.Nodes[:idx], f.Nodes[idx+1:]...)
	return nil
}
