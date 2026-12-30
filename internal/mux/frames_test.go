package mux

import (
	"bytes"
	"io"
	"net"
	"sync/atomic"
	"testing"
)

// writeCounter counts the writes a session makes to the carrier: each one is a TLS
// record and at least one packet, and the filter on Iranian paths counts packets.
type writeCounter struct {
	net.Conn
	writes atomic.Int64
}

func (w *writeCounter) Write(p []byte) (int, error) { w.writes.Add(1); return w.Conn.Write(p) }

// A data frame's header and body leave in one carrier write (yamux upstream writes them
// separately, two packets per frame).
func TestFrameIsOneCarrierWrite(t *testing.T) {
	a, b := net.Pipe()
	ca := &writeCounter{Conn: a}
	cli, err := Dialer(ca, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := Listener(b, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	defer srv.Close()
	go func() {
		st, err := srv.Accept()
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, st)
	}()
	st, err := cli.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	const frames = 200
	msg := bytes.Repeat([]byte{1}, 100)
	before := ca.writes.Load()
	for i := 0; i < frames; i++ {
		if _, err := st.Write(msg); err != nil {
			t.Fatal(err)
		}
	}
	if got := ca.writes.Load() - before; got > frames+frames/10 {
		t.Fatalf("%d carrier writes for %d frames, want about one each", got, frames)
	}
}
