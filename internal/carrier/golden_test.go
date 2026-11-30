package carrier

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"hstun/internal/testutil"
	"hstun/internal/tlshello"
)

// The golden tests compare hstun's ClientHello with the hellos captured from a real
// Chrome (scripts/capture-chrome-hello.sh). They fail when the profile changes and
// when someone refreshes the samples without looking: the JA4 of each sample set is
// pinned below and must be updated together with the samples.

const samples = "profiles/chrome158/"

// Chrome 158's JA4 per connection type (JA4_c with the GREASE signature algorithm dropped).
var chromeJA4 = map[string]string{
	"ws":            "t13d1516h1_8daaf6152771_5b37b36a67c0",
	"ws-resumed":    "t13d1517h1_8daaf6152771_c4a234726a38",
	"fetch":         "t13d1517h2_8daaf6152771_cb7bf5808d99",
	"fetch-resumed": "t13d1518h2_8daaf6152771_e2d80978ab2e",
}

func loadSamples(t *testing.T, kind string) []*tlshello.Hello {
	t.Helper()
	hs, err := tlshello.ReadFile(samples + kind + ".hex")
	if err != nil {
		t.Fatal(err)
	}
	if len(hs) < 16 {
		t.Fatalf("%s: only %d samples", kind, len(hs))
	}
	return hs
}

func TestChromeSamplesAreWhatTheProfileClaims(t *testing.T) {
	for kind, want := range chromeJA4 {
		for i, h := range loadSamples(t, kind) {
			if got := h.JA4(); got != want {
				t.Errorf("%s sample %d: JA4 %s, pinned %s", kind, i, got, want)
			}
		}
	}
	b, err := os.ReadFile(samples + "ws.hex")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmt.Sprintf("Chrome %d.", ChromeMajor)) {
		t.Errorf("ws.hex is not from Chrome %d (ChromeMajor)", ChromeMajor)
	}
	// The profile is built from one of the WebSocket samples.
	spec, err := tlshello.Read(strings.NewReader(chromeHello))
	if err != nil || len(spec) != 1 {
		t.Fatalf("spec.hex: %v (%d records)", err, len(spec))
	}
	if !strings.Contains(string(b), hex.EncodeToString(spec[0].Raw)) {
		t.Error("spec.hex is not one of the ws.hex samples")
	}
	fb, err := os.ReadFile(samples + "fetch.hex")
	if err != nil {
		t.Fatal(err)
	}
	fspec, err := tlshello.Read(strings.NewReader(chromeFetchHello))
	if err != nil || len(fspec) != 1 {
		t.Fatalf("fetch-spec.hex: %v (%d records)", err, len(fspec))
	}
	if !strings.Contains(string(fb), hex.EncodeToString(fspec[0].Raw)) {
		t.Error("fetch-spec.hex is not one of the fetch.hex samples")
	}
}

func hstunHellos(t *testing.T, fp string, n int) []*tlshello.Hello {
	t.Helper()
	return hstunHellosOf(t, fp, n, false)
}

// hstunHellosOf records n hellos; with fetch, the fetch hello (HandshakeFetch).
func hstunHellosOf(t *testing.T, fp string, n int, fetch bool) []*tlshello.Hello {
	t.Helper()
	var out []*tlshello.Hello
	for i := 0; i < n; i++ {
		o := opts(t, fp, "www.example.org")
		hs := o.Handshake
		if fetch {
			hs = o.HandshakeFetch
		}
		h := captureHelloFn(t, hs)
		p, err := tlshello.Parse(h.raw)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// The chrome profile has no structural difference from Chrome's WebSocket hello.
func TestChromeHelloMatchesCapturedChrome(t *testing.T) {
	ref := loadSamples(t, "ws")
	got := hstunHellos(t, "chrome", 24)
	if d := tlshello.Diff(ref, got); len(d) > 0 {
		t.Fatalf("hstun's chrome hello differs from Chrome %d's WebSocket hello:\n%s\n\n%s", ChromeMajor, strings.Join(d, "\n"),
			tlshello.Report("chrome", ref, "hstun", got))
	}
	for _, h := range got {
		if h.JA4() != chromeJA4["ws"] {
			t.Fatalf("JA4 %s", h.JA4())
		}
	}
	// Per-connection randomness that the diff reduces to positions: the values
	// and the order must actually vary, as Chrome's do.
	orders, sigGrease, ext1 := map[string]bool{}, map[uint16]bool{}, map[uint16]bool{}
	for _, h := range got {
		orders[fmt.Sprint(h.ExtTypes()[1:len(h.Exts)-1])] = true
		sigGrease[h.SigAlgs[0]] = true
		ext1[h.Exts[0].Type] = true
	}
	if len(orders) < 20 || len(sigGrease) < 4 || len(ext1) < 4 {
		t.Errorf("too little variation in 24 hellos: %d orders, %d sigalg GREASE values, %d GREASE extension values", len(orders), len(sigGrease), len(ext1))
	}
}

// The fetch hello (http2 = auto on the http and chunk carriers) has no
// structural difference from Chrome's fetch hello: ALPN h2, http/1.1 and ALPS.
func TestChromeFetchHelloMatchesCapturedChrome(t *testing.T) {
	ref := loadSamples(t, "fetch")
	got := hstunHellosOf(t, "chrome", 24, true)
	if d := tlshello.Diff(ref, got); len(d) > 0 {
		t.Fatalf("hstun's fetch hello differs from Chrome %d's fetch hello:\n%s\n\n%s", ChromeMajor, strings.Join(d, "\n"),
			tlshello.Report("chrome", ref, "hstun", got))
	}
	for _, h := range got {
		if h.JA4() != chromeJA4["fetch"] {
			t.Fatalf("JA4 %s, want %s", h.JA4(), chromeJA4["fetch"])
		}
	}
	// The library presets of older Chrome versions offer h2 too; the others keep http/1.1.
	for fp, h2 := range map[string]bool{"chrome133": true, "chrome_nopq": true, "firefox": false, "go": false} {
		o := opts(t, fp, "www.example.org")
		h := captureHelloFn(t, o.HandshakeFetch)
		if got := strings.Join(h.alpn, ","); (got == "h2,http/1.1") != h2 {
			t.Errorf("%s fetch hello: ALPN %s", fp, got)
		}
	}
}

// Against a browser fetch the only differences are the ones that come from
// offering http/1.1 alone (no h2, hence no ALPS): see docs/https-parity-plan.md.
func TestChromeHelloDiffersFromAFetchOnlyInALPN(t *testing.T) {
	got := hstunHellos(t, "chrome", 8)
	var names []string
	for _, d := range tlshello.Diff(loadSamples(t, "fetch"), got) {
		names = append(names, d[:strings.Index(d, ":")])
	}
	sort.Strings(names)
	want := []string{"ALPN", "ALPS", "JA4_a", "JA4_c (sigalg GREASE dropped)", "extension set (sorted, no GREASE)"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Errorf("differences from Chrome's fetch hello: %v, want %v", names, want)
	}
}

// A resumed connection (a ticket in the cache) looks like Chrome's resumed
// WebSocket hello: pre_shared_key last, the second GREASE extension before it.
func TestChromeResumedHelloMatchesCapturedChrome(t *testing.T) {
	t.Run("ws", func(t *testing.T) { testResumedHello(t, false) })
	t.Run("fetch", func(t *testing.T) { testResumedHello(t, true) })
}

func testResumedHello(t *testing.T, fetch bool) {
	certPath, keyPath := testutil.Cert(t)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var firsts [][]byte
	ln := tls.NewListener(recordingListener{inner, func(b []byte) { mu.Lock(); firsts = append(firsts, b); mu.Unlock() }},
		&tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}})
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _ = c.(*tls.Conn).Handshake(); _, _ = io.Copy(io.Discard, c) }()
		}
	}()
	var got []*tlshello.Hello
	for i := 0; i < 8; i++ {
		tc, err := ClientTLS("localhost", "ca_file", certPath, "", false) // a new config: a new, empty session cache
		if err != nil {
			t.Fatal(err)
		}
		o := Options{TLS: tc, Fingerprint: "chrome"}
		for j := 0; j < 2; j++ {
			raw, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			hs := o.Handshake
			if fetch {
				hs = o.HandshakeFetch
			}
			c, err := hs(ctx, raw)
			cancel()
			if err == nil && fetch != (ALPN(c) == "h2") {
				t.Fatalf("fetch=%v negotiated %q", fetch, ALPN(c))
			}
			if err != nil {
				t.Fatal(err)
			}
			_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond)) // let the ticket arrive
			_, _ = c.Read(make([]byte, 1))
			_ = c.Close()
		}
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		if len(firsts) != 2*(i+1) {
			mu.Unlock()
			t.Fatalf("%d hellos recorded", len(firsts))
		}
		h, err := tlshello.Parse(firsts[len(firsts)-1])
		mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if !h.PSK {
			t.Fatal("second connection did not offer the ticket")
		}
		got = append(got, h)
	}
	kind := "ws-resumed"
	if fetch {
		kind = "fetch-resumed"
	}
	if d := tlshello.Diff(loadSamples(t, kind), got); len(d) > 0 {
		t.Fatalf("hstun's resumed hello differs from Chrome's:\n%s", strings.Join(d, "\n"))
	}
}

// recordingListener hands the first TLS record of every connection to rec.
type recordingListener struct {
	net.Listener
	rec func([]byte)
}

func (l recordingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &firstRecordConn{Conn: c, rec: l.rec}, nil
}

type firstRecordConn struct {
	net.Conn
	buf  []byte
	done bool
	rec  func([]byte)
}

func (c *firstRecordConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if !c.done && n > 0 {
		c.buf = append(c.buf, p[:n]...)
		if len(c.buf) >= 5 && len(c.buf) >= 5+int(binary.BigEndian.Uint16(c.buf[3:5])) {
			c.done = true
			c.rec(append([]byte(nil), c.buf[:5+int(binary.BigEndian.Uint16(c.buf[3:5]))]...))
		}
	}
	return n, err
}

func TestSecCHUAFollowsChromesAlgorithm(t *testing.T) {
	cases := map[int]string{
		158: `"Chromium";v="158", "Not.A/Brand";v="24", "Google Chrome";v="158"`, // captured from Chrome 158
		133: `"Not(A:Brand";v="99", "Google Chrome";v="133", "Chromium";v="133"`,
		120: `"Not_A Brand";v="8", "Chromium";v="120", "Google Chrome";v="120"`,
	}
	for m, want := range cases {
		if got := secCHUA(m); got != want {
			t.Errorf("Chrome %d: %s, want %s", m, got, want)
		}
	}
	for fp, m := range map[string]int{"chrome": ChromeMajor, "": ChromeMajor, "chrome133": 133, "chrome_nopq": 120} {
		r, _ := http.NewRequest("POST", "https://www.example.org/x", nil)
		(Options{Fingerprint: fp}).browserHeaders(r)
		ua := (Options{Fingerprint: fp}).UA()
		if !strings.Contains(ua, fmt.Sprintf("Chrome/%d.", m)) || !strings.Contains(r.Header.Get("Sec-Ch-Ua"), fmt.Sprintf(`"Google Chrome";v="%d"`, m)) {
			t.Errorf("%q: UA %q and Sec-CH-UA %q are not both Chrome %d", fp, ua, r.Header.Get("Sec-Ch-Ua"), m)
		}
	}
	if !strings.Contains(DefaultUserAgent, fmt.Sprintf("Chrome/%d.", ChromeMajor)) {
		t.Errorf("DefaultUserAgent %q is not Chrome %d", DefaultUserAgent, ChromeMajor)
	}
}
