// Package agent is the hstun node agent (hstun node-agent): it runs on a host that has hstun exits, finds them, and offers the panel a small, fixed set of
// operations over HTTPS. Every change is made by calling hstun-ctl, so hstun's own safe-edit, backup and rollback logic stays in one place.
package agent

// Unit is one systemd unit of an inbound.
type Unit struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// Path is one public road to an inbound (hstun-ctl path list).
type Path struct {
	ID       string   `json:"id"`
	Address  string   `json:"address"`
	TLS      string   `json:"tls"`
	Carriers []string `json:"carriers"`
	Edges    []string `json:"edges,omitempty"`
	Label    string   `json:"label"`
	// ECH: "cloudflare", "custom" (a key of its own) or empty; the lines of this path then carry ech=... (hstun-ctl path add --ech).
	ECH string `json:"ech,omitempty"`
}

// Inbound is one hstun exit instance on this host.
type Inbound struct {
	ID          string   `json:"id"` // "default" for /etc/hstun, else the NAME of /etc/hstun-NAME
	Role        string   `json:"role"`
	Mode        string   `json:"mode"` // direct, nginx, cloudflared, ...
	Listen      string   `json:"listen,omitempty"`
	Domain      string   `json:"domain,omitempty"`
	Carriers    []string `json:"carriers,omitempty"`
	UDP         string   `json:"udp,omitempty"` // off, dns, on
	Version     string   `json:"version,omitempty"`
	Units       []Unit   `json:"units,omitempty"`
	Healthy     bool     `json:"healthy"` // every service unit is active
	PerUserKeys bool     `json:"per_user_keys"`
	Counting    bool     `json:"counting"` // byte counting and quotas are on
	Paths       []Path   `json:"paths,omitempty"`
	Users       int      `json:"users"` // active users
	Sessions    int      `json:"sessions"`
	Error       string   `json:"error,omitempty"` // why a part could not be read
}

// User is one per-user key of an inbound.
type User struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Created    string `json:"created,omitempty"`
	Expires    string `json:"expires"` // RFC 3339, or "never"
	Mbit       int    `json:"mbit"`
	State      string `json:"state"` // active, expired, revoked
	Up         int64  `json:"up"`    // bytes of the current quota period
	Down       int64  `json:"down"`
	Quota      int64  `json:"quota"` // bytes, 0 = none
	Reset      string `json:"reset,omitempty"`
	PeriodEnd  int64  `json:"period_end,omitempty"`
	LastSeen   int64  `json:"last_seen,omitempty"`
	Sessions   int    `json:"sessions"` // connected now
	OverQuota  bool   `json:"over_quota"`
	LifetimeUp int64  `json:"lifetime_up"`
	LifetimeDn int64  `json:"lifetime_down"`
	Usage      bool   `json:"usage"` // the numbers above come from the exit's counters (false: byte counting is off, the numbers are zero)
}

// Session is one connected client of an inbound (the exit's own /stats).
type Session struct {
	Name    string `json:"name"`
	Carrier string `json:"carrier"`
	IP      string `json:"ip"`
	Since   string `json:"since"`
	Streams int    `json:"streams"`
}

// NewUser is the body of "add a user".
type NewUser struct {
	Name    string `json:"name"`
	Expires string `json:"expires,omitempty"` // 30d, 12h, YYYY-MM-DD, never or empty = no expiry
	Mbit    int    `json:"mbit,omitempty"`
	Quota   int64  `json:"quota,omitempty"` // bytes
	Reset   string `json:"reset,omitempty"` // none, daily, weekly, monthly
}

// UserPatch is the body of "change a user"; nil fields stay as they are.
type UserPatch struct {
	Quota      *int64  `json:"quota,omitempty"`
	Reset      *string `json:"reset,omitempty"`
	Expires    *string `json:"expires,omitempty"`
	ResetUsage bool    `json:"reset_usage,omitempty"`
}

// NewPath is the body of "add a path".
type NewPath struct {
	ID       string   `json:"id"`
	Address  string   `json:"address"`
	Carriers []string `json:"carriers,omitempty"`
	Edges    []string `json:"edges,omitempty"`
	TLS      string   `json:"tls,omitempty"`
	Label    string   `json:"label,omitempty"`
	// ECH is "cloudflare", "custom" (a key of its own) or empty: the lines of this path carry ech=..., so a client hides the hostname.
	ECH string `json:"ech,omitempty"`
}

// Lines is what "user lines" prints: private, it holds the user's key.
type Lines struct {
	Private bool       `json:"private"`
	User    string     `json:"user"`
	Exit    string     `json:"exit"`
	Lines   []LineItem `json:"lines"`
}

// LineItem is one hstun:// share line.
type LineItem struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Carrier string `json:"carrier"`
	Server  string `json:"server"`
	Connect string `json:"connect,omitempty"`
	TLS     string `json:"tls,omitempty"`
	Line    string `json:"line"`
}
