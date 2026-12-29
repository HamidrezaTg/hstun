package tun

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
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

// queryName is the first question's name of a DNS query ("" when it does not parse), lower case, no final dot.
func queryName(q []byte) string {
	if len(q) < 13 || q[4] != 0 || q[5] != 1 { // exactly one question
		return ""
	}
	var b []byte
	for i := 12; i < len(q); {
		l := int(q[i])
		if l == 0 {
			return string(b)
		}
		if l&0xC0 != 0 || i+1+l > len(q) {
			return ""
		}
		if len(b) > 0 {
			b = append(b, '.')
		}
		for _, c := range q[i+1 : i+1+l] {
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			b = append(b, c)
		}
		i += 1 + l
		if len(b) > 255 {
			return ""
		}
	}
	return ""
}

// answerIPv4s lists the A records of a DNS answer and the smallest TTL among them.
func answerIPv4s(m []byte) (ips []netip.Addr, ttl uint32) {
	if len(m) < 12 {
		return nil, 0
	}
	qd, an := int(binary.BigEndian.Uint16(m[4:])), int(binary.BigEndian.Uint16(m[6:]))
	skip := func(i int) int { // past one name
		for i < len(m) {
			l := int(m[i])
			switch {
			case l == 0:
				return i + 1
			case l&0xC0 == 0xC0:
				return i + 2
			case l&0xC0 != 0:
				return -1
			}
			i += 1 + l
		}
		return -1
	}
	i := 12
	for ; qd > 0; qd-- {
		if i = skip(i); i < 0 || i+4 > len(m) {
			return nil, 0
		}
		i += 4
	}
	for ; an > 0; an-- {
		if i = skip(i); i < 0 || i+10 > len(m) {
			return ips, ttl
		}
		typ, class, t := binary.BigEndian.Uint16(m[i:]), binary.BigEndian.Uint16(m[i+2:]), binary.BigEndian.Uint32(m[i+4:])
		n := int(binary.BigEndian.Uint16(m[i+8:]))
		i += 10
		if i+n > len(m) {
			return ips, ttl
		}
		if typ == 1 && class == 1 && n == 4 {
			ips = append(ips, netip.AddrFrom4([4]byte(m[i:i+4])))
			if ttl == 0 || t < ttl {
				ttl = t
			}
		}
		i += n
	}
	return ips, ttl
}
