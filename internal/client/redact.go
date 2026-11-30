package client

import (
	"errors"
	"net/url"
	"strings"
)

// The carriers' errors carry the URL they dialed ("Get \"https://host/ws_path\":
// ..." from net/http, through coder/websocket and httpmode). The path is a
// secret of the exit (with the server name it confirms an hstun exit in one
// probe), and the logs are made to be copied and shared, so every error that
// leaves dialCarrierRaw has the URL's path replaced by "/…" and the configured
// paths taken out wherever else they appear.

// redactedErr keeps the original error for errors.Is / errors.As (timeouts,
// TLS failures) and only changes the text.
type redactedErr struct {
	err error
	msg string
}

func (r *redactedErr) Error() string { return r.msg }
func (r *redactedErr) Unwrap() error { return r.err }

// redactURL keeps the scheme and the host of a URL and drops the rest.
func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "…"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactErr returns err with the dialed URLs and the given secret paths
// removed from its text; err itself when there is nothing to remove.
func redactErr(err error, paths ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	out := msg
	for e := err; e != nil; e = errors.Unwrap(e) {
		if ue, ok := e.(*url.Error); ok && ue.URL != "" {
			out = strings.ReplaceAll(out, ue.URL, redactURL(ue.URL))
		}
	}
	for _, p := range paths {
		p = strings.TrimRight(p, "/")
		if p != "" {
			out = strings.ReplaceAll(out, p, "/…")
		}
	}
	if out == msg {
		return err
	}
	return &redactedErr{err: err, msg: out}
}
