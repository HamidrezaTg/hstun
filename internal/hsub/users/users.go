// Package users holds the users file: who may fetch which subscription.
//
// The file is JSON, mode 0600, replaced atomically (temp file + rename). The CLI changes it under an
// flock; the server only reads it and re-reads it when its modification time or size changes.
package users

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hstun/internal/hsub/hline"
)

// HLine is one hstun share line of a user.
type HLine struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

// Node is a host that runs a node agent (and so hstun exits). The token and the pin come from the agent's join string.
type Node struct {
	Name    string    `json:"name"` // a short label, also the exit part of the line names: [A-Za-z0-9_-]{1,24}
	Addr    string    `json:"addr"` // host:port of the agent
	Token   string    `json:"token"`
	SPKI    string    `json:"spki"`
	Added   time.Time `json:"added"`
	Enabled bool      `json:"enabled"`
}

// Attach is one inbound given to a user. The panel keeps the user's key alive on that exit and caches its share lines.
type Attach struct {
	Node    string   `json:"node"`
	Inbound string   `json:"inbound"`
	Paths   []string `json:"paths,omitempty"` // empty = every path of the inbound

	// what the reconciler learned (written by the server, not by the CLI)
	KeyID     string  `json:"key_id,omitempty"`
	Lines     []HLine `json:"lines,omitempty"`
	LinesAt   int64   `json:"lines_at,omitempty"`
	LinesFor  string  `json:"lines_for,omitempty"` // "keyid|paths|label" the cached lines were made for
	State     string  `json:"state,omitempty"`     // ok, cut, pending, error
	Err       string  `json:"err,omitempty"`
	Up        int64   `json:"up,omitempty"` // bytes of the current period on this exit
	Down      int64   `json:"down,omitempty"`
	LifeUp    int64   `json:"life_up,omitempty"`
	LifeDown  int64   `json:"life_down,omitempty"`
	Online    int     `json:"online,omitempty"`
	LastSeen  int64   `json:"last_seen,omitempty"` // last time the exit saw the user (Unix)
	Seen      int64   `json:"seen,omitempty"`      // when the exit was last read successfully
	NeedReset bool    `json:"need_reset,omitempty"`
}

// Same reports whether two attachments name the same inbound.
func (a Attach) Same(b Attach) bool { return a.Node == b.Node && a.Inbound == b.Inbound }

// Revoke is a key that must be revoked on an exit (a detached inbound or a deleted user). It stays in the file until the exit confirmed.
type Revoke struct {
	Node    string `json:"node"`
	Inbound string `json:"inbound"`
	Name    string `json:"name"`
	Since   int64  `json:"since"`
}

// User is one subscriber.
type User struct {
	Name      string    `json:"name"`
	Token     string    `json:"token"`
	Title     string    `json:"title,omitempty"`
	Note      string    `json:"note,omitempty"`
	Interval  int       `json:"interval,omitempty"` // Profile-Update-Interval, hours
	Enabled   bool      `json:"enabled"`
	Created   time.Time `json:"created"`
	Expire    int64     `json:"expire,omitempty"` // Unix seconds, 0 = never
	Total     int64     `json:"total,omitempty"`  // bytes for all attached inbounds together, 0 = no limit
	Reset     string    `json:"reset,omitempty"`  // none, daily, weekly, monthly
	ResetDay  int       `json:"reset_day,omitempty"`
	NextReset int64     `json:"next_reset,omitempty"` // Unix seconds
	Mbit      int       `json:"mbit,omitempty"`       // speed limit per key, 0 = none
	Attach    []Attach  `json:"attach,omitempty"`
	HStun     []HLine   `json:"hstun,omitempty"` // lines added by hand (kept as they are)
	Over      bool      `json:"over,omitempty"`  // the total quota is used up (set by the server)
}

// File is the on-disk document.
type File struct {
	Version int      `json:"version,omitempty"`
	Nodes   []Node   `json:"nodes,omitempty"`
	Revoke  []Revoke `json:"revoke,omitempty"`
	Users   []User   `json:"users"`
}

// CurrentVersion is the file format of this release; a file of hsub 0.2 is read and rewritten.
const CurrentVersion = 2

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)
var nodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,24}$`)
var inboundRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
var pathRe = regexp.MustCompile(`^[a-z0-9_-]{1,16}$`)

// ValidName reports whether s is an acceptable user name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// Reserved are the words hstun-ctl reads as commands: a user (and so a key) named like one would make hstun-ctl run that command.
var Reserved = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`exit entry status test logs restart update show-join show-secret uninstall clean adopt forget doctor edit rollback
		backup restore rotate-secret pin user scan-edges watch decoy notify version sub menu help path install panel node-agent add list revoke set lines usage reset-usage`) {
		Reserved[w] = true
	}
}

// CheckNewName is the check for a name that is about to be created: ValidName, a letter or digit first (a leading dash or dot would be read
// as a flag by hstun-ctl), and not a word hstun-ctl treats as a command. Names already in a users file only have to pass ValidName.
func CheckNewName(s string) error {
	if !ValidName(s) {
		return errors.New("the name must be 1-64 of A-Z a-z 0-9 . _ @ + -")
	}
	c := s[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
		return errors.New("the name must start with a letter or a digit")
	}
	if Reserved[strings.ToLower(s)] || Reserved[strings.ToLower(KeyName(s))] {
		return fmt.Errorf("%q is a word hstun-ctl reads as a command: pick another name", s)
	}
	return nil
}

// SafeKeyName reports whether name is safe to hand to hstun-ctl as the name of a key.
func SafeKeyName(name string) bool {
	if name == "" || len(name) > 32 || Reserved[strings.ToLower(name)] {
		return false
	}
	c := name[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// ValidNodeName reports whether s is an acceptable node name.
func ValidNodeName(s string) bool { return nodeRe.MatchString(s) }

// KeyName is the name of the user's key on the exits: a user name without the characters hstun does not accept.
func KeyName(user string) string {
	b := []byte(user)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			b[i] = '-'
		}
	}
	if len(b) > 32 {
		b = b[:32]
	}
	return string(b)
}

// NewToken returns 32 random URL-safe characters (192 bits).
func NewToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Validate checks the whole file.
func (f *File) Validate() error {
	nodes := map[string]bool{}
	for _, n := range f.Nodes {
		if !nodeRe.MatchString(n.Name) {
			return fmt.Errorf("node %q: name must be 1-24 of A-Z a-z 0-9 _ -", n.Name)
		}
		if nodes[n.Name] {
			return fmt.Errorf("node %q appears twice", n.Name)
		}
		nodes[n.Name] = true
		if n.Addr == "" || n.Token == "" || n.SPKI == "" {
			return fmt.Errorf("node %q: address, token and pin are required", n.Name)
		}
		if h, port, err := net.SplitHostPort(n.Addr); err != nil || h == "" || port == "" || len(n.Addr) > 255 {
			return fmt.Errorf("node %q: the address must be host:port", n.Name)
		}
		if len(n.Token) > 256 || len(n.SPKI) > 128 || strings.ContainsAny(n.Token+n.SPKI+n.Addr, " \t\r\n\x00") {
			return fmt.Errorf("node %q: the token or the pin is not valid", n.Name)
		}
	}
	names, tokens, keys := map[string]bool{}, map[string]bool{}, map[string]string{}
	for i := range f.Users {
		u := &f.Users[i]
		if !ValidName(u.Name) {
			return fmt.Errorf("user %q: name must be 1-64 of A-Z a-z 0-9 . _ @ + -", u.Name)
		}
		if names[u.Name] {
			return fmt.Errorf("user %q appears twice", u.Name)
		}
		names[u.Name] = true
		if other, dup := keys[KeyName(u.Name)]; dup {
			return fmt.Errorf("users %q and %q would share the key name %q on the exits", other, u.Name, KeyName(u.Name))
		}
		keys[KeyName(u.Name)] = u.Name
		if len(u.Token) < 22 {
			return fmt.Errorf("user %q: token shorter than 22 characters", u.Name)
		}
		if tokens[u.Token] {
			return fmt.Errorf("user %q: token is shared with another user", u.Name)
		}
		tokens[u.Token] = true
		switch u.Reset {
		case "", "none", "daily", "weekly", "monthly":
		default:
			return fmt.Errorf("user %q: reset must be none, daily, weekly or monthly", u.Name)
		}
		if u.ResetDay < 0 || u.ResetDay > 28 || u.Total < 0 || u.Mbit < 0 || u.Expire < 0 || u.Interval < 0 || u.Interval > 24*30 {
			return fmt.Errorf("user %q: a limit is out of range", u.Name)
		}
		if len(u.Title) > 200 || len(u.Note) > 1000 || strings.ContainsAny(u.Title+u.Note, "\r\n\x00") {
			return fmt.Errorf("user %q: the title or note is too long or has a line break", u.Name)
		}
		seen := map[string]bool{}
		for _, a := range u.Attach {
			if !nodeRe.MatchString(a.Node) || !inboundRe.MatchString(a.Inbound) {
				return fmt.Errorf("user %q: attachment %q/%q is not valid", u.Name, a.Node, a.Inbound)
			}
			if !nodes[a.Node] {
				return fmt.Errorf("user %q: node %q is not defined", u.Name, a.Node)
			}
			if seen[a.Node+"/"+a.Inbound] {
				return fmt.Errorf("user %q: %s/%s is attached twice", u.Name, a.Node, a.Inbound)
			}
			seen[a.Node+"/"+a.Inbound] = true
			for _, p := range a.Paths {
				if !pathRe.MatchString(p) {
					return fmt.Errorf("user %q: path id %q is not valid", u.Name, p)
				}
			}
			for _, h := range a.Lines {
				if _, err := hline.Parse(h.Line); err != nil {
					return fmt.Errorf("user %q: cached line %q: %w", u.Name, h.Name, err)
				}
			}
		}
		for _, h := range u.HStun {
			if _, err := hline.Parse(h.Line); err != nil {
				return fmt.Errorf("user %q: hstun line %q: %w", u.Name, h.Name, err)
			}
		}
	}
	for _, r := range f.Revoke {
		if !nodeRe.MatchString(r.Node) || !inboundRe.MatchString(r.Inbound) || !inboundRe.MatchString(r.Name) {
			return fmt.Errorf("revoke entry %q/%q/%q is not valid", r.Node, r.Inbound, r.Name)
		}
	}
	return nil
}

// FindNode returns the node with that name.
func (f *File) FindNode(name string) *Node {
	for i := range f.Nodes {
		if f.Nodes[i].Name == name {
			return &f.Nodes[i]
		}
	}
	return nil
}

// Find returns the user with that name.
func (f *File) Find(name string) *User {
	for i := range f.Users {
		if f.Users[i].Name == name {
			return &f.Users[i]
		}
	}
	return nil
}

// Lookup finds a user by token. It compares against every user without stopping early, so the time
// does not depend on which prefix matched.
func (f *File) Lookup(token string) *User {
	var hit *User
	for i := range f.Users {
		u := &f.Users[i]
		if subtle.ConstantTimeCompare([]byte(u.Token), []byte(token)) == 1 {
			hit = u
		}
	}
	return hit
}

// AddRevoke queues a key for revocation (once).
func (f *File) AddRevoke(node, inbound, name string, now int64) {
	for _, r := range f.Revoke {
		if r.Node == node && r.Inbound == inbound && r.Name == name {
			return
		}
	}
	f.Revoke = append(f.Revoke, Revoke{Node: node, Inbound: inbound, Name: name, Since: now})
}

// DropRevoke removes a queued revocation (an inbound that is attached again keeps its key).
func (f *File) DropRevoke(node, inbound, name string) {
	keep := f.Revoke[:0]
	for _, r := range f.Revoke {
		if !(r.Node == node && r.Inbound == inbound && r.Name == name) {
			keep = append(keep, r)
		}
	}
	f.Revoke = keep
}

// UsedBytes is what the user used in the current period over all attached inbounds.
func (u *User) UsedBytes() (up, down int64) {
	for _, a := range u.Attach {
		up += a.Up
		down += a.Down
	}
	return
}

// Sort orders users by name (stable listing).
func (f *File) Sort() {
	sort.Slice(f.Users, func(i, j int) bool { return f.Users[i].Name < f.Users[j].Name })
}

// Parse decodes and validates users file content.
func Parse(b []byte) (*File, error) {
	var f File
	// unknown keys are ignored: a file of 0.2 still has upstreams and usage records, which 0.3 drops on the next write
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("users file: %w", err)
	}
	return &f, f.Validate()
}

// Read loads the users file; a missing file is an empty one.
func Read(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return &File{}, nil
	}
	return Parse(b)
}

// Write replaces the file atomically with mode 0600.
func Write(path string, f *File) error {
	if err := f.Validate(); err != nil {
		return err
	}
	f.Sort()
	f.Version = CurrentVersion
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// the first write over a file of 0.2 keeps it, as it held upstreams and usage records that 0.3 drops
	if old, err := os.ReadFile(path); err == nil && !strings.Contains(string(old), `"version"`) && len(strings.TrimSpace(string(old))) > 0 {
		if _, err := os.Stat(path + ".bak-0.2"); errors.Is(err, fs.ErrNotExist) {
			_ = os.WriteFile(path+".bak-0.2", old, 0o600)
		}
	}
	tmp, err := os.CreateTemp(dir, ".users-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Update runs fn on the current file under an exclusive lock and writes the result.
func Update(path string, fn func(*File) error) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	unlock, err := lockFile(lock)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := Read(path)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	return Write(path, f)
}

// Stamp identifies a version of the file for change detection.
type Stamp struct {
	MTime time.Time
	Size  int64
	Exist bool
}

// StatStamp returns the stamp of path.
func StatStamp(path string) Stamp {
	st, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{MTime: st.ModTime(), Size: st.Size(), Exist: true}
}

// CheckMode returns a warning when the file is readable by group or others.
func CheckMode(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Sprintf("%s has mode %04o; it holds secrets, use chmod 600", path, st.Mode().Perm())
	}
	return ""
}
