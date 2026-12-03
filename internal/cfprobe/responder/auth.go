// Package responder is the exit-side half of `hstun cfprobe`: an optional HTTP
// handler (server config `cfprobe = true`) that serves random bytes, accepts
// bytes, echoes, and reports what it received, so the client can measure where
// a path cuts a connection. Every request carries a header MAC; anything else
// gets the decoy's 404.
package responder

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Header is the request header that carries the MAC.
const Header = "X-Cf-Auth"

// Window is how far a request's timestamp may be from the responder's clock.
const Window = 2 * time.Minute

// DeriveKey turns a key (the hstun secret or a probe key) into the MAC key, so
// the raw secret is never used as an HMAC key for this protocol.
func DeriveKey(key []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("hstun-cfprobe-key-v1"))
	return m.Sum(nil)
}

func mac(dk []byte, method, uri string, ts int64, nonce string) []byte {
	m := hmac.New(sha256.New, dk)
	m.Write([]byte("hstun-cfprobe-v1\n" + method + "\n" + uri + "\n" + strconv.FormatInt(ts, 10) + "\n" + nonce))
	return m.Sum(nil)
}

// Sign returns the header value for a request: v1.<unix>.<nonce>.<mac>. uri is
// the request target exactly as sent (path and query).
func Sign(key []byte, method, uri string, now time.Time) string {
	var n [8]byte
	_, _ = rand.Read(n[:])
	nonce := hex.EncodeToString(n[:])
	ts := now.Unix()
	return "v1." + strconv.FormatInt(ts, 10) + "." + nonce + "." + hex.EncodeToString(mac(DeriveKey(key), method, uri, ts, nonce))
}

var errAuth = errors.New("bad auth")

// verify checks a header value against the derived keys and returns the nonce.
func verify(dks [][]byte, value, method, uri string, now time.Time) (string, error) {
	p := strings.Split(value, ".")
	if len(p) != 4 || p[0] != "v1" || len(p[2]) != 16 {
		return "", errAuth
	}
	ts, err := strconv.ParseInt(p[1], 10, 64)
	if err != nil {
		return "", errAuth
	}
	if d := now.Sub(time.Unix(ts, 0)); d > Window || d < -Window {
		return "", errAuth
	}
	got, err := hex.DecodeString(p[3])
	if err != nil {
		return "", errAuth
	}
	ok := false
	for _, dk := range dks {
		if hmac.Equal(got, mac(dk, method, uri, ts, p[2])) {
			ok = true
		}
	}
	if !ok {
		return "", errAuth
	}
	return p[2], nil
}
