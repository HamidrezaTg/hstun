//go:build linux

package tun

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
)

// fdDevice is a Device on one end of a socket pair, standing in for a Wintun adapter.
type fdDevice struct{ fd int }

func (f *fdDevice) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	n, err := unix.Read(f.fd, bufs[0][offset:])
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	sizes[0] = n
	return 1, nil
}

func (f *fdDevice) Write(bufs [][]byte, offset int) (int, error) {
	for i, b := range bufs {
		if _, err := unix.Write(f.fd, b[offset:]); err != nil {
			return i, err
		}
	}
	return len(bufs), nil
}

func (f *fdDevice) BatchSize() int { return 1 }

func (f *fdDevice) Close() error { return unix.Shutdown(f.fd, unix.SHUT_RDWR) }

func TestDeviceStackCarriesTCP(t *testing.T) {
	fa, fb := pair(t)
	echo := echoServer(t)
	st, err := NewWithDevice(&fdDevice{fd: fa}, Config{
		DialTCP: func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dev := device(t, fb)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := gonet.DialContextTCP(ctx, dev, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 51, 100, 7}), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("dial through the device stack: %v", err)
	}
	want := bytes.Repeat([]byte("wintun "), 30000)
	go func() { _, _ = c.Write(want) }()
	got := make([]byte, len(want))
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("echo through the device stack: %v", err)
	}
	c.Close()
	if st.Stats.TCPOpened.Load() != 1 {
		t.Fatalf("tcp opened %d, want 1", st.Stats.TCPOpened.Load())
	}
	done := make(chan struct{})
	go func() { st.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close hangs")
	}
	unix.Close(fa)
}
