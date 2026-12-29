// Package sub reads subscriptions: a URL that lists PTunnel (hstun) servers.
//
// A body is one of: base64 (standard or URL-safe, padded or not, with or
// without line breaks) of newline-separated lines; the lines themselves. The
// metadata (title, update interval, usage, links) comes from the HTTP headers,
// or from "#key: value" lines in the body when the headers are missing. The
// entries are hstun share lines (hstun://<pair body>#name, see package pair) or
// pair codes (hstun-pair:...), one per line. Anything else that looks like an
// entry (vless://, vmess://, trojan://, ss://, other schemes, a JSON Xray
// config) is foreign: Parse still reads the hstun entries but returns a
// *ForeignError, and the app refuses such a subscription as a whole.
package sub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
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
)

// UserAgent is sent by Fetch. Panels such as 3x-ui answer unknown agents
// with the base64 form, which every client understands.
var UserAgent = "PTunnel/dev"

// Entry is one server of a subscription.
type Entry struct {
	Kind string `json:"kind"` // always hstun
	// Raw is the share line or the pair code.
	Raw  string `json:"raw"`
	Name string `json:"name"`
	// Group names the exit and user (pair.Code.GroupID): entries with the same group are paths to one server.
	Group string `json:"group"`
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
	// Skipped counts lines that were not understood (or were duplicates, or past MaxEntries).
	Skipped int
	// Foreign counts entries that are not hstun ones (vless://, vmess://, JSON configs, ...); Parse also returns
	// a *ForeignError when it is not 0.
	Foreign int
	Title   string
	// Interval is the update interval the provider asks for (0 = not said).
	Interval   time.Duration
	Userinfo   *Userinfo
	SupportURL string
	WebPageURL string
	// Announce is a short message from the provider (header "Announce": plain text or "base64:<utf-8>", like Hiddify's), at most
	// MaxAnnounce characters, control characters removed; AnnounceURL ("Announce-Url", https or http) is a page it points to.
	Announce, AnnounceURL string
	// Report is true when the response carried the header "PTunnel-Report: 1": the subscription's server takes diagnostics reports
	// at <subscription URL>/report and answers /asn (see the app's diagnostics).
	Report bool
	// Mirrors are backup addresses of the same subscription, from the header "PTunnel-Mirrors: <url>, <url>": absolute https URLs
	// (at most MaxMirrors, each at most MaxMirrorLen bytes, no duplicates; anything else is dropped). A client that cannot reach the
	// main URL tries them in order. They are secrets like the main URL: never log them.
	Mirrors []string
}

const (
	// MaxMirrors is how many mirror URLs are read from a response.
	MaxMirrors = 5
	// MaxMirrorLen is the longest mirror URL accepted.
	MaxMirrorLen = 2048
	// MaxAnnounce is the longest announcement kept, in characters.
	MaxAnnounce = 280
)

// ErrNoEntries is returned when a body holds no usable server. An app should
// keep what it has: an empty answer is more likely a broken panel than a wish
// to delete everything.
var ErrNoEntries = errors.New("sub: no servers found in the subscription")

// ErrForeign is what errors.Is says of a *ForeignError.
var ErrForeign = errors.New("sub: the subscription has links PTunnel can't use")

// ForeignError is returned by Parse when the body has entries that are not hstun lines or pair codes. The Result
// returned with it still holds the hstun entries, but a caller should not use any of them.
type ForeignError struct {
	Count   int
	Schemes []string // sorted, lower case ("json" for a JSON config)
}

func (e *ForeignError) Error() string {
	return fmt.Sprintf("sub: the subscription has %d link(s) PTunnel can't use (%s)", e.Count, strings.Join(e.Schemes, ", "))
}

// Is makes errors.Is(err, ErrForeign) true.
func (e *ForeignError) Is(target error) bool { return target == ErrForeign }

// LangFragment is how the app tells Fetch its language: a URL ending in "#ptunnel-lang=fa" is fetched with "Accept-Language: fa".
const LangFragment = "ptunnel-lang="

var langTagRe = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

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
	var foreign map[string]bool
	if isJSON(text) {
		foreign = parseJSON(text, &res)
	} else {
		foreign = parseLines(text, &res, meta)
	}
	h := mergeHeaders(headers, meta)
	applyHeaders(&res, h)
	if res.Foreign > 0 {
		fe := &ForeignError{Count: res.Foreign}
		for k := range foreign {
			fe.Schemes = append(fe.Schemes, k)
		}
		sort.Strings(fe.Schemes)
		return res, fe
	}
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

// schemeRe is what a share line starts with: a URL scheme and "://".
var schemeRe = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*)://`)

func parseLines(text []byte, res *Result, meta http.Header) map[string]bool {
	c := &collector{res: res, seen: map[string]bool{}}
	foreign := map[string]bool{}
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
		e, scheme, ok := parseLine(line)
		switch {
		case ok:
			c.add(e)
		case scheme != "" && scheme != "hstun":
			res.Foreign++
			foreign[scheme] = true
		default:
			res.Skipped++
		}
	}
	return foreign
}

// parseLine reads an hstun share line or a pair code. When it is neither, scheme is the line's URL scheme in lower
// case ("" when the line is not a URL at all or is a web link, "hstun" for an hstun line that does not parse).
func parseLine(line string) (e Entry, scheme string, ok bool) {
	if strings.HasPrefix(line, "hstun-pair:") {
		code, err := pair.Parse(line)
		if err != nil {
			return Entry{}, "", false
		}
		return Entry{Kind: KindHstun, Raw: line, Name: code.Name, Group: code.GroupID(), Key: hstunKey(code)}, "", true
	}
	m := schemeRe.FindStringSubmatch(line)
	if m == nil {
		return Entry{}, "", false
	}
	scheme = strings.ToLower(m[1])
	if scheme == "http" || scheme == "https" {
		return Entry{}, "", false // a page link, not a server
	}
	if scheme != "hstun" {
		return Entry{}, scheme, false
	}
	code, err := pair.Parse(line)
	if err != nil {
		return Entry{}, "hstun", false
	}
	return Entry{Kind: KindHstun, Raw: line, Name: code.Name, Group: code.GroupID(), Key: hstunKey(code)}, "hstun", true
}

// hstunKey identifies an exit entry: the server and carrier, and the user
// token id when there is one, and the connect edges when it has any (a panel gives each user their own line). The
// secret is not part of it, so a rotated secret updates the profile instead of adding one.
func hstunKey(c *pair.Code) string {
	id := "-"
	if c.User != "" {
		if t, err := auth.ParseUserTokenHex(c.User); err == nil {
			id = t.IDHex()
		}
	}
	k := "hstun:" + c.Server + "|" + orStr(c.Carrier, "ws") + "|" + id
	if c.Connect != "" {
		k += "|" + c.Connect // paths that differ only in their edge addresses are different entries
	}
	return k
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

func orStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// parseJSON counts the Xray configs of a JSON body as foreign entries (PTunnel does not run them).
func parseJSON(text []byte, res *Result) map[string]bool {
	foreign := map[string]bool{}
	var items []json.RawMessage
	t := bytes.TrimSpace(text)
	if t[0] == '[' {
		if err := json.Unmarshal(t, &items); err != nil {
			res.Skipped++
			return foreign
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
		if outs, _ := cfg["outbounds"].([]any); len(outs) == 0 {
			res.Skipped++
			continue
		}
		res.Foreign++
		foreign["json"] = true
	}
	return foreign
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
	res.Announce = cleanAnnounce(decodeTitle(h.Get("Announce")))
	if res.Announce != "" {
		res.AnnounceURL = webURL(h.Get("Announce-Url"))
	}
	res.Report = strings.TrimSpace(h.Get("PTunnel-Report")) == "1"
	res.Mirrors = ParseMirrors(h.Values("PTunnel-Mirrors"))
}

// ParseMirrors reads the values of a PTunnel-Mirrors header (each a comma separated list): absolute https URLs with a host and no
// user info, at most MaxMirrors of MaxMirrorLen bytes, in the order given, without duplicates.
func ParseMirrors(values []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" || len(part) > MaxMirrorLen || seen[part] || len(out) >= MaxMirrors {
				continue
			}
			u, err := url.Parse(part)
			if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Hostname() == "" {
				continue
			}
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}

func webURL(s string) string {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return s
	}
	return ""
}

// cleanAnnounce drops control characters (a line break becomes a space) and cuts the text at MaxAnnounce characters.
func cleanAnnounce(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			r = ' '
		}
		if r < ' ' || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x202e || r == 0x2066 || r == 0x2067 || r == 0x2068 || r == 0x2069 || r == 0x202a || r == 0x202b || r == 0x202c || r == 0x202d {
			continue // control and bidi-override characters
		}
		if n++; n > MaxAnnounce {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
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
	// the app puts its language in the fragment ("#ptunnel-lang=fa"); a fragment is never sent, so it becomes Accept-Language
	lang := ""
	if v, ok := strings.CutPrefix(u.Fragment, LangFragment); ok && langTagRe.MatchString(v) {
		lang = v
		u.Fragment = ""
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
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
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
