package cfprobe

import "time"

// SchemaVersion of the JSONL records.
const SchemaVersion = 1

// Variant says how one connection is made. Zero values are the baseline.
type Variant struct {
	Factor      string `json:"factor"`           // base, sni, edge, fp, alpn, shape, record, seg, nodelay, pace, ws, front
	SNI         string `json:"sni,omitempty"`    // TLS server name ("" = the target's)
	Host        string `json:"host,omitempty"`   // HTTP Host ("" = the target's)
	Edge        string `json:"edge,omitempty"`   // ip:port dialed ("" = the target address)
	Fingerprint string `json:"fp,omitempty"`     // ClientHello profile
	ALPN        string `json:"alpn,omitempty"`   // requested: http/1.1, h2, auto
	Method      string `json:"method,omitempty"` // GET/POST/PUT
	ContentType string `json:"ct,omitempty"`     // of the body (up) or asked of the responder (down)
	PathShape   string `json:"path,omitempty"`   // plain, ext, deep
	Record      int    `json:"record,omitempty"` // size of each write above TLS (about one TLS record), bytes
	Seg         int    `json:"seg,omitempty"`    // TCP write size below TLS, bytes
	Nagle       bool   `json:"nagle,omitempty"`  // TCP_NODELAY off
	Rate        int    `json:"rate,omitempty"`   // bytes per second pacing (0 = none)
	WS          bool   `json:"ws,omitempty"`     // websocket upgrade instead of plain HTTP
	Label       string `json:"label,omitempty"`  // human name of the variant value
}

// Trial is one transfer on one fresh connection.
type Trial struct {
	Dir      string `json:"dir"` // down, up
	N        int64  `json:"n"`   // bytes asked for
	OK       bool   `json:"ok"`
	Body     int64  `json:"body"` // bytes through (down: received; up: as the responder saw them, -1 unknown)
	WireUp   int64  `json:"wire_up"`
	WireDown int64  `json:"wire_down"`
	Outcome  string `json:"outcome"` // ok, blackhole, reset, closed, tls_alert, timeout, dial_error, tls_error, http_<code>, budget, error
	Status   int    `json:"status,omitempty"`
	ALPN     string `json:"alpn,omitempty"`
	StallMs  int64  `json:"stall_ms,omitempty"` // request start to the last byte that arrived
	TotalMs  int64  `json:"total_ms"`
	Err      string `json:"err,omitempty"`
}

// Result is what one experiment step produced.
type Result struct {
	Exp  string  `json:"exp"`  // A, B, C, D
	Name string  `json:"name"` // threshold, cumulative, handshake, front, idle, lifetime, rate, ...
	Dir  string  `json:"dir,omitempty"`
	V    Variant `json:"variant"`

	Cut           bool   `json:"cut"`                      // the transfer was cut
	Threshold     int64  `json:"threshold"`                // body bytes that still got through (best estimate); -1 unknown
	ThresholdWire int64  `json:"threshold_wire,omitempty"` // the same counted at the TCP socket, handshake included
	Limit         int64  `json:"limit,omitempty"`          // largest size tried; without a cut the threshold is at least this
	Mode          string `json:"mode,omitempty"`           // how it ended: blackhole, reset, closed, ...
	StallMs       int64  `json:"stall_ms,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	Status        int    `json:"status,omitempty"`
	ALPN          string `json:"alpn,omitempty"` // negotiated

	Metrics map[string]float64 `json:"metrics,omitempty"`
	Notes   []string           `json:"notes,omitempty"`
	Trials  []Trial            `json:"trials,omitempty"`
}

// Record is one JSONL line: one execution of the selected experiments.
type Record struct {
	Schema      int       `json:"schema"`
	Start       time.Time `json:"start"` // UTC
	HourUTC     int       `json:"hour_utc"`
	Version     string    `json:"version"`
	Label       string    `json:"label,omitempty"`
	Target      string    `json:"target"` // host name only: never the secret path or key
	Seed        int64     `json:"seed"`
	BudgetBytes int64     `json:"budget_bytes"`
	SpentBytes  int64     `json:"spent_bytes"`
	ElapsedMs   int64     `json:"elapsed_ms"`
	Truncated   string    `json:"truncated,omitempty"` // "budget", "time" or ""
	Exps        []string  `json:"exps"`
	Results     []Result  `json:"results"`
}
