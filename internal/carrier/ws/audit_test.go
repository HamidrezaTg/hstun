package ws

import (
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"hstun/internal/decoy"
)

// F2-05 (with F1-04): a malformed upgrade on ws_path got 426 or 400 with the
// websocket library's plain-text reason, which confirms the path. Anything that is
// not a complete upgrade must get exactly the site's 404 for a missing path.
func TestAuditMalformedUpgradeIs404(t *testing.T) {
	site, err := decoy.New("", "audit-seed")
	if err != nil {
		t.Fatal(err)
	}
	h := site.Wrap(Handler(func(c net.Conn, r *http.Request) { c.Close() }))
	missing := httptest.NewRecorder()
	site.Wrap(http.HandlerFunc(decoy.NotFound)).ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/nope", nil))
	key := "dGhlIHNhbXBsZSBub25jZQ=="
	for _, hdr := range []map[string]string{
		{"Upgrade": "websocket"},
		{"Upgrade": "websocket", "Connection": "Upgrade"},
		{"Upgrade": "websocket", "Connection": "Upgrade", "Sec-WebSocket-Version": "13"},
		{"Upgrade": "websocket", "Connection": "Upgrade", "Sec-WebSocket-Version": "12", "Sec-WebSocket-Key": key},
		{"Upgrade": "websocket", "Connection": "Upgrade", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "short"},
		{"Upgrade": "websocket", "Connection": "Upgrade", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": key, "Origin": "http://[::1"},
		{"Connection": "Upgrade", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": key},
	} {
		r := httptest.NewRequest(http.MethodGet, "/secret", nil)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != missing.Code || w.Body.String() != missing.Body.String() || !reflect.DeepEqual(w.Header(), missing.Header()) {
			t.Errorf("%v -> %d %v %q, a missing path -> %d %v", hdr, w.Code, w.Header(), w.Body.String(), missing.Code, missing.Header())
		}
	}
}
