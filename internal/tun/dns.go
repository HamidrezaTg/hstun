package tun

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

// DNSOverTCP returns a DNS function that sends each query to server
// ("ip:53") over a TCP connection from dial (a tunnel stream), as RFC 1035
// section 4.2.2 frames it: a two-byte length, then the message.
func DNSOverTCP(dial func(ctx context.Context, addr string) (net.Conn, error), server string) func(context.Context, []byte) ([]byte, error) {
	return func(ctx context.Context, q []byte) ([]byte, error) {
		if len(q) < 12 || len(q) > 65535 {
			return nil, errors.New("dns: bad query size")
		}
		c, err := dial(ctx, server)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		if dl, ok := ctx.Deadline(); ok {
			_ = c.SetDeadline(dl)
		} else {
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		}
		msg := make([]byte, 2+len(q))
		binary.BigEndian.PutUint16(msg, uint16(len(q)))
		copy(msg[2:], q)
		if _, err := c.Write(msg); err != nil {
			return nil, err
		}
		var l [2]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return nil, err
		}
		ans := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(c, ans); err != nil {
			return nil, err
		}
		return ans, nil
	}
}
