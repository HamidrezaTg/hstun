package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"

	"hstun/internal/sub"
)

type subEntryJSON struct {
	Kind  string `json:"kind"`
	Raw   string `json:"raw"`
	Name  string `json:"name"`
	Group string `json:"group"`
	Key   string `json:"key"`
}

type subResultJSON struct {
	Entries    []subEntryJSON `json:"entries"`
	Skipped    int            `json:"skipped"`
	Foreign    int            `json:"foreign"`
	Title      string         `json:"title"`
	IntervalS  int64          `json:"interval_s"`
	Userinfo   *sub.Userinfo  `json:"userinfo"`
	SupportURL string         `json:"support_url"`
	WebPageURL string         `json:"web_page_url"`
	Report     bool           `json:"report"`
	// Announce is the provider's message (header "Announce"), AnnounceURL the page it points to.
	Announce    string `json:"announce,omitempty"`
	AnnounceURL string `json:"announce_url,omitempty"`
	// Mirrors are the backup addresses the response listed (header "PTunnel-Mirrors"); they are secrets like the main URL.
	Mirrors []string `json:"mirrors,omitempty"`
}

// FetchSub downloads a subscription (see package sub) and returns it as JSON:
//
//	{"entries": [{"kind": "hstun", "raw", "name", "group", "key"}], "skipped": 0,
//	 "title": "", "interval_s": 0, "userinfo": {"upload","download","total","expire"} | null,
//	 "support_url": "", "web_page_url": "", "report": false, "mirrors": []}   (report: the response had the header "PTunnel-Report: 1"; mirrors: its "PTunnel-Mirrors" backup addresses)
//
// "group" is the same for the lines that reach the same exit as the same user (paths of one server). A subscription
// with any entry that is not an hstun line or pair code (vless://, vmess://, JSON configs, ...) is refused: the answer
// is {"error": "...", "foreign": N} with N > 0 and no entries.
//
// When the tunnel is up the request goes through it (the exit dials the
// panel), else it goes direct. The URL may hold a secret; it is never logged.
func FetchSub(url string) (string, error) {
	mu.Lock()
	in := cur
	mu.Unlock()
	var dial func(context.Context, string) (net.Conn, error)
	if in != nil {
		dial = in.up.Dial
	}
	return fetchSubVia(context.Background(), dial, url)
}

// fetchSubVia fetches through dial, or direct when dial is nil.
func fetchSubVia(ctx context.Context, dial func(context.Context, string) (net.Conn, error), url string) (string, error) {
	var client *http.Client
	if dial != nil {
		tr := &http.Transport{
			DialContext:       func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) },
			DisableKeepAlives: true,
		}
		defer tr.CloseIdleConnections()
		client = &http.Client{Transport: tr}
	} else {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DisableKeepAlives = true
		defer tr.CloseIdleConnections()
		client = &http.Client{Transport: tr}
	}
	sub.UserAgent = "PTunnel/" + version
	r, err := sub.Fetch(ctx, client, url)
	var fe *sub.ForeignError
	if errors.As(err, &fe) {
		b, _ := json.Marshal(map[string]any{"error": fe.Error(), "foreign": fe.Count})
		return string(b), nil
	}
	if err != nil {
		return "", err
	}
	out := subResultJSON{Entries: make([]subEntryJSON, 0, len(r.Entries)), Skipped: r.Skipped, Foreign: r.Foreign, Title: r.Title,
		IntervalS: int64(r.Interval.Seconds()), Userinfo: r.Userinfo, SupportURL: r.SupportURL, WebPageURL: r.WebPageURL, Report: r.Report, Mirrors: r.Mirrors,
		Announce: r.Announce, AnnounceURL: r.AnnounceURL}
	for _, e := range r.Entries {
		out.Entries = append(out.Entries, subEntryJSON(e))
	}
	b, err := json.Marshal(out)
	return string(b), err
}
