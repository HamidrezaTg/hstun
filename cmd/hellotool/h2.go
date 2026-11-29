package main

import (
	"bytes"
	"crypto/tls"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"hstun/internal/h2wire"
)

// The h2 page drives the browser through the request types of hstun's http
// carrier. A path with ?close=1 gets a GOAWAY after its answer, so the next
// request opens a new connection and its preface is recorded with that request
// as the first one. The rest go on one kept connection (later requests show
// HPACK at work).
const h2page = `<!doctype html><meta charset="utf-8"><title>capture</title><script>
const N = %d;
const body = () => new Uint8Array(1000);
const post = u => fetch(u, {method: "POST", body: body(), headers: {"Content-Type": "application/octet-stream"}}).catch(() => {});
const empty = u => fetch(u, {method: "POST", headers: {"Content-Type": "application/octet-stream"}}).catch(() => {});
const get = u => fetch(u).catch(() => {});
const xhr = u => new Promise(r => { const x = new XMLHttpRequest(); x.open("POST", u); x.setRequestHeader("Content-Type", "application/octet-stream"); x.onloadend = r; x.send(body()); });
(async () => {
  await get("/start?close=1");
  for (let i = 0; i < N; i++) await post("/p" + i + "?close=1");
  for (let i = 0; i < N; i++) await get("/g" + i + "?close=1");
  for (let i = 0; i < N; i++) await empty("/e" + i + "?close=1");
  for (let i = 0; i < 4; i++) { await post("/kp" + i); await get("/kg" + i); await empty("/ke" + i); await xhr("/kx" + i); }
  await get("/done");
})();
</script>`

// h2serve is a loopback HTTPS server that speaks HTTP/2 only and records what
// the client sends on every connection (after TLS), for scripts/capture-chrome-h2.sh.
func h2serve(args []string) error {
	fs := flag.NewFlagSet("h2serve", flag.ExitOnError)
	out := fs.String("out", "h2.hex", "sample file to write")
	n := fs.Int("n", 8, "new connections per request type")
	timeout := fs.Duration("timeout", 3*time.Minute, "give up after")
	header := fs.String("header", "", "comment line written at the top of the file")
	_ = fs.Parse(args)
	cert, spki, err := selfSigned()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	fmt.Printf("PORT=%d\nSPKI=%s\n", ln.Addr().(*net.TCPAddr).Port, spki)
	tl := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}})
	var mu sync.Mutex
	var samples []h2wire.Sample
	done := make(chan struct{})
	var once sync.Once
	go func() {
		for {
			c, err := tl.Accept()
			if err != nil {
				return
			}
			go func() {
				rec := &recorder{r: c}
				first, finished := serveH2(c, rec, *n)
				if finished {
					once.Do(func() { close(done) })
				}
				mu.Lock()
				samples = append(samples, h2wire.Sample{Note: first, Raw: rec.buf.Bytes()})
				mu.Unlock()
			}()
		}
	}()
	select {
	case <-done:
	case <-time.After(*timeout):
		fmt.Fprintln(os.Stderr, "timeout: writing what was captured")
	}
	time.Sleep(300 * time.Millisecond)
	_ = tl.Close()
	mu.Lock()
	defer mu.Unlock()
	var b strings.Builder
	if *header != "" {
		b.WriteString("# " + *header + "\n")
	}
	fmt.Fprintf(&b, "# HTTP/2 client side of %d connections (plaintext after TLS), hex; \"## first request\" before each\n", len(samples))
	for _, s := range samples {
		fmt.Fprintf(&b, "## %s\n%s\n", s.Note, hex.EncodeToString(s.Raw))
		if c, err := h2wire.Parse(s.Raw); err == nil {
			fmt.Printf("--- connection, first request %s\n%s", s.Note, c.Describe())
		}
	}
	return os.WriteFile(*out, []byte(b.String()), 0o644)
}

type recorder struct {
	r   io.Reader
	buf bytes.Buffer
}

func (r *recorder) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 && r.buf.Len() < 1<<20 {
		r.buf.Write(p[:n])
	}
	return n, err
}

// serveH2 answers requests on one connection until the client goes away or a
// ?close=1 answer has been sent. It returns "METHOD path" of the first request.
func serveH2(c net.Conn, rec *recorder, n int) (first string, finished bool) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(60 * time.Second))
	pre := make([]byte, len(h2wire.Preface))
	if _, err := io.ReadFull(rec, pre); err != nil || string(pre) != h2wire.Preface {
		return "no preface", false
	}
	fr := http2.NewFramer(c, rec)
	fr.ReadMetaHeaders = hpack.NewDecoder(65536, nil)
	_ = fr.WriteSettings(http2.Setting{ID: http2.SettingMaxConcurrentStreams, Val: 100})
	var hbuf bytes.Buffer
	enc := hpack.NewEncoder(&hbuf)
	reqs := map[uint32][2]string{}
	answer := func(id uint32) bool {
		m := reqs[id]
		path := m[1]
		hbuf.Reset()
		body := "ok"
		ct := "text/plain"
		if path == "/" {
			body, ct = fmt.Sprintf(h2page, n), "text/html"
		}
		_ = enc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
		_ = enc.WriteField(hpack.HeaderField{Name: "content-type", Value: ct})
		_ = enc.WriteField(hpack.HeaderField{Name: "cache-control", Value: "no-store"})
		if path == "/" {
			_ = enc.WriteField(hpack.HeaderField{Name: "set-cookie", Value: "sid=0123456789abcdef; Path=/; Secure; HttpOnly"})
		}
		_ = fr.WriteHeaders(http2.HeadersFrameParam{StreamID: id, BlockFragment: hbuf.Bytes(), EndHeaders: true})
		_ = fr.WriteData(id, true, []byte(body))
		if strings.HasPrefix(path, "/done") {
			finished = true
		}
		if strings.Contains(path, "close=1") {
			_ = fr.WriteGoAway(id, http2.ErrCodeNo, nil)
			time.Sleep(200 * time.Millisecond)
			return true
		}
		return false
	}
	for {
		f, err := fr.ReadFrame()
		if err != nil {
			return first, finished
		}
		switch f := f.(type) {
		case *http2.SettingsFrame:
			if !f.IsAck() {
				_ = fr.WriteSettingsAck()
			}
		case *http2.PingFrame:
			if !f.IsAck() {
				_ = fr.WritePing(true, f.Data)
			}
		case *http2.MetaHeadersFrame:
			reqs[f.StreamID] = [2]string{f.PseudoValue("method"), f.PseudoValue("path")}
			if first == "" {
				first = f.PseudoValue("method") + " " + f.PseudoValue("path")
			}
			if f.StreamEnded() && answer(f.StreamID) {
				return first, finished
			}
		case *http2.DataFrame:
			if f.StreamEnded() && answer(f.StreamID) {
				return first, finished
			}
		}
	}
}

func h2show(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("h2show FILE")
	}
	ss, err := h2wire.ReadFile(args[0])
	if err != nil {
		return err
	}
	for _, s := range ss {
		c, err := h2wire.Parse(s.Raw)
		if err != nil {
			return err
		}
		fmt.Printf("--- connection, first request %s\n%s", s.Note, c.Describe())
	}
	return nil
}
