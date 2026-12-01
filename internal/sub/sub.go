// Package sub reads subscriptions: a URL that lists exits (and other proxy
// servers) the way v2rayNG, Hiddify and 3x-ui panels serve them.
//
// A body is one of: base64 (standard or URL-safe, padded or not, with or
// without line breaks) of newline-separated share lines; the lines
// themselves; a JSON array of Xray configs (the 3x-ui JSON subscription); or
// one JSON object. The metadata (title, update interval, usage, links) comes
// from the HTTP headers, or from "#key: value" lines in the body when the
// headers are missing. hstun share lines (hstun://<pair body>#name, see
// package pair) are the entries of an hstun exit; Xray links and configs are
// run by the embedded Xray core (packages xlink and xrun) when it can, else the
// app keeps them greyed out.
package sub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hstun/internal/auth"
	"hstun/internal/pair"
)

const (
	// MaxBody is the largest subscription body read or accepted.
	MaxBody = 1 << 20
	// MaxEntries is how many entries one subscription may list.
	MaxEntries = 2000
	// FetchTimeout bounds one Fetch.
	FetchTimeout = 15 * time.Second

	KindHstun = "hstun"
	KindXray  = "xray"
)

// UserAgent is sent by Fetch. Panels such as 3x-ui answer unknown agents
// with the base64 form, which every client understands.
var UserAgent = "PTunnel/dev"

// Entry is one server of a subscription.
type Entry struct {
	Kind string `json:"kind"` // hstun or xray
	// Raw is the share line, or for a JSON config one object re-marshalled.
	Raw  string `json:"raw"`
	Name string `json:"name"`
	// Key identifies the server across refreshes (not the name, which edits change).
	Key string `json:"key"`
}

// Userinfo is the Subscription-Userinfo header: bytes used and allowed, and
// the expiry as unix seconds (0 = none).
type Userinfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// Result is a parsed subscription.
type Result struct {
	Entries []Entry
	// Skipped counts lines and configs that were not understood (or were duplicates, or past MaxEntries).
	Skipped int
	Title   string
	// Interval is the update interval the provider asks for (0 = not said).
	Interval   time.Duration
	Userinfo   *Userinfo
	SupportURL string
	WebPageURL string
}

// ErrNoEntries is returned when a body holds no usable server. An app should
// keep what it has: an empty answer is more likely a broken panel than a wish
// to delete everything.
var ErrNoEntries = errors.New("sub: no servers found in the subscription")

var commentHeader = regexp.MustCompile(`^#\s*([A-Za-z][A-Za-z-]*)\s*:\s*(.*)$`)

// Parse reads a subscription body; headers may be nil.
func Parse(body []byte, headers http.Header) (Result, error) {
	var res Result
	if len(body) > MaxBody {
		return res, fmt.Errorf("sub: the subscription is larger than %d bytes", MaxBody)
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	meta := http.Header{}
	text := decodeBody(body)
	if isJSON(text) {
		parseJSON(text, &res)
	} else {
		parseLines(text, &res, meta)
	}
	h := mergeHeaders(headers, meta)
	applyHeaders(&res, h)
	if len(res.Entries) == 0 {
		return res, ErrNoEntries
	}
	return res, nil
}

// decodeBody turns a base64 body into its text; anything else is returned as is.
func decodeBody(body []byte) []byte {
	t := bytes.TrimSpace(body)
	if len(t) == 0 || isJSON(t) {
		return t
	}
	compact := make([]byte, 0, len(t))
	for _, c := range t {
		switch {
		case c == '\n' || c == '\r' || c == ' ' || c == '\t':
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/', c == '-', c == '_', c == '=':
			compact = append(compact, c)
		default:
			return t // a plain list of lines (':' and '#' are not base64)
		}
	}
	s := string(compact)
	// Encodings in turn; padding, if any, is dropped so one raw decoder suffices per alphabet.
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && utf8.Valid(b) {
			return bytes.TrimSpace(b)
		}
	}
	return t
}

func isJSON(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 0 && (b[0] == '[' || b[0] == '{')
}

type collector struct {
	res  *Result
	seen map[string]bool
}

func (c *collector) add(e Entry) {
	switch {
	case len(c.res.Entries) >= MaxEntries, c.seen[e.Key]:
		c.res.Skipped++
	default:
		c.seen[e.Key] = true
		c.res.Entries = append(c.res.Entries, e)
	}
}

func parseLines(text []byte, res *Result, meta http.Header) {
	c := &collector{res: res, seen: map[string]bool{}}
	for _, line := range strings.Split(string(text), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#"):
			if m := commentHeader.FindStringSubmatch(line); m != nil {
				meta.Add(m[1], strings.TrimSpace(m[2]))
			}
			continue
		}
		e, ok := parseLine(line)
		if !ok {
			res.Skipped++
			continue
		}
		c.add(e)
	}
}

var xraySchemes = map[string]bool{"vless": true, "vmess": true, "trojan": true, "ss": true, "hysteria2": true, "hy2": true, "tuic": true}

func parseLine(line string) (Entry, bool) {
	i := strings.Index(line, "://")
	if i <= 0 {
		return Entry{}, false
	}
	scheme := strings.ToLower(line[:i])
	switch {
	case scheme == "hstun":
		code, err := pair.Parse(line)
		if err != nil {
			return Entry{}, false
		}
		return Entry{Kind: KindHstun, Raw: line, Name: code.Name, Key: hstunKey(code)}, true
	case xraySchemes[scheme]:
		return parseLink(scheme, line)
	}
	return Entry{}, false
}

// hstunKey identifies an exit entry: the server and carrier, and the user
// token id when there is one (a panel gives each user their own line). The
// secret is not part of it, so a rotated secret updates the profile instead of adding one.
func hstunKey(c *pair.Code) string {
	id := "-"
	if c.User != "" {
		if t, err := auth.ParseUserTokenHex(c.User); err == nil {
			id = t.IDHex()
		}
	}
	return "hstun:" + c.Server + "|" + orStr(c.Carrier, "ws") + "|" + id
}

func parseLink(scheme, line string) (Entry, bool) {
	e := Entry{Kind: KindXray, Raw: line}
	base, frag, _ := strings.Cut(line, "#")
	e.Name = unescape(frag)
	switch scheme {
	case "vmess":
		var v struct {
			PS   string `json:"ps"`
			Add  string `json:"add"`
			Port any    `json:"port"`
			ID   string `json:"id"`
		}
		b, ok := b64(strings.TrimPrefix(base, line[:len("vmess://")]))
		if !ok || json.Unmarshal(b, &v) != nil || v.Add == "" {
			return Entry{}, false
		}
		e.Name = orStr(v.PS, e.Name)
		e.Key = fmt.Sprintf("vmess://%s@%s:%v", v.ID, v.Add, v.Port)
		return e, true
	case "ss":
		e.Key = ssKey(base)
		if e.Key == "" {
			return Entry{}, false
		}
		return e, true
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return Entry{}, false
	}
	user := ""
	if u.User != nil {
		user = u.User.Username() // the uuid or password (tuic: uuid:password, only the uuid)
	}
	e.Key = scheme + "://" + user + "@" + u.Host
	return e, true
}

// ssKey handles both ss:// forms: base64(method:pass)@host:port and base64(method:pass@host:port).
func ssKey(base string) string {
	rest := strings.TrimPrefix(base, "ss://")
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		host := rest[at+1:]
		if q := strings.IndexAny(host, "/?"); q >= 0 {
			host = host[:q]
		}
		cred := rest[:at]
		if b, ok := b64(cred); ok {
			cred = string(b)
		} else if d, err := url.PathUnescape(cred); err == nil {
			cred = d
		}
		_, pass, _ := strings.Cut(cred, ":")
		if host == "" || pass == "" {
			return ""
		}
		return "ss://" + pass + "@" + host
	}
	if b, ok := b64(rest); ok {
		s := string(b)
		if at := strings.LastIndex(s, "@"); at >= 0 {
			if _, pass, ok := strings.Cut(s[:at], ":"); ok && pass != "" && s[at+1:] != "" {
				return "ss://" + pass + "@" + s[at+1:]
			}
		}
	}
	return ""
}

func b64(s string) ([]byte, bool) {
	s = strings.TrimRight(strings.Join(strings.Fields(s), ""), "=")
	if s == "" {
		return nil, false
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, true
		}
	}
	return nil, false
}

func unescape(s string) string {
	if n, err := url.PathUnescape(s); err == nil {
		return strings.TrimSpace(n)
	}
	return strings.TrimSpace(s)
}

func orStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func parseJSON(text []byte, res *Result) {
	c := &collector{res: res, seen: map[string]bool{}}
	var items []json.RawMessage
	t := bytes.TrimSpace(text)
	if t[0] == '[' {
		if err := json.Unmarshal(t, &items); err != nil {
			res.Skipped++
			return
		}
	} else {
		items = []json.RawMessage{t}
	}
	for _, it := range items {
		var cfg map[string]any
		if err := json.Unmarshal(it, &cfg); err != nil {
			res.Skipped++
			continue
		}
		outs, _ := cfg["outbounds"].([]any)
		if len(outs) == 0 {
			res.Skipped++
			continue
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			res.Skipped++
			continue
		}
		name, _ := cfg["remarks"].(string)
		c.add(Entry{Kind: KindXray, Raw: string(raw), Name: strings.TrimSpace(name), Key: jsonKey(outs, raw)})
	}
}

// jsonKey: the first proxy outbound's address, port and id or password.
func jsonKey(outs []any, raw []byte) string {
	for _, o := range outs {
		ob, _ := o.(map[string]any)
		proto, _ := ob["protocol"].(string)
		switch proto {
		case "", "freedom", "blackhole", "dns", "loopback":
			continue
		}
		st, _ := ob["settings"].(map[string]any)
		var addr, port, id any
		switch {
		case st["vnext"] != nil:
			v, _ := st["vnext"].([]any)
			if len(v) > 0 {
				m, _ := v[0].(map[string]any)
				addr, port = m["address"], m["port"]
				if us, _ := m["users"].([]any); len(us) > 0 {
					u, _ := us[0].(map[string]any)
					id = u["id"]
				}
			}
		case st["servers"] != nil:
			v, _ := st["servers"].([]any)
			if len(v) > 0 {
				m, _ := v[0].(map[string]any)
				addr, port = m["address"], m["port"]
				id = m["password"]
			}
		default: // the flat form of newer Xray: settings.address/port/id
			addr, port, id = st["address"], st["port"], st["id"]
		}
		if addr != nil {
			return fmt.Sprintf("%s://%v@%v:%v", proto, orAny(id, ""), addr, orAny(port, ""))
		}
	}
	h := sha256.Sum256(raw)
	return "xray-json:" + hex.EncodeToString(h[:8])
}

func orAny(v, def any) any {
	if v == nil {
		return def
	}
	return v
}

func mergeHeaders(h, body http.Header) http.Header {
	out := http.Header{}
	for k, v := range body {
		out[http.CanonicalHeaderKey(k)] = v
	}
	for k, v := range h {
		if len(v) > 0 && strings.TrimSpace(v[0]) != "" {
			out[http.CanonicalHeaderKey(k)] = v // real headers win over the body's
		}
	}
	return out
}

func applyHeaders(res *Result, h http.Header) {
	res.Title = decodeTitle(h.Get("Profile-Title"))
	if v := strings.TrimSpace(h.Get("Profile-Update-Interval")); v != "" {
		if hours, err := strconv.ParseFloat(v, 64); err == nil && hours > 0 && hours < 24*365 {
			res.Interval = time.Duration(hours * float64(time.Hour))
		}
	}
	res.Userinfo = parseUserinfo(h.Get("Subscription-Userinfo"))
	res.SupportURL = webURL(h.Get("Support-Url"))
	res.WebPageURL = webURL(h.Get("Profile-Web-Page-Url"))
}

func webURL(s string) string {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return s
	}
	return ""
}

func decodeTitle(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "base64:"); ok {
		if b, ok := b64(rest); ok && utf8.Valid(b) {
			return strings.TrimSpace(string(b))
		}
		return ""
	}
	return s
}

func parseUserinfo(s string) *Userinfo {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var u Userinfo
	found := false
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64) // some panels write 1.5e9
		if err != nil || f < 0 || f > 1<<62 {
			continue
		}
		n := int64(f)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "upload":
			u.Upload, found = n, true
		case "download":
			u.Download, found = n, true
		case "total":
			u.Total, found = n, true
		case "expire":
			u.Expire, found = n, true
		}
	}
	if !found {
		return nil
	}
	return &u
}

// Fetch downloads and parses a subscription: GET with a PTunnel User-Agent,
// 15 s in all, http and https only (also across redirects), status 200, body
// at most MaxBody. A nil client uses a default one.
func Fetch(ctx context.Context, client *http.Client, rawURL string) (Result, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Result{}, errors.New("sub: the address must be an http or https URL")
	}
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	c := http.Client{}
	if client != nil {
		c = *client
	}
	prev := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("sub: redirect to a non-http address")
		}
		if prev != nil {
			return prev(req, via)
		}
		if len(via) >= 5 {
			return errors.New("sub: too many redirects")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := c.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("sub: %w", urlErrorWithoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("sub: the server answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return Result{}, fmt.Errorf("sub: %w", urlErrorWithoutURL(err))
	}
	return Parse(body, resp.Header)
}

// urlErrorWithoutURL drops the URL from a transport error: it can hold the
// subscription's token, and errors end up in the app's UI and logs.
func urlErrorWithoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
