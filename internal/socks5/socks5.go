// Package socks5 is a minimal SOCKS5 server side: CONNECT, and UDP ASSOCIATE
// (RFC 1928 section 7, no fragmentation), without authentication or with
// username/password (RFC 1929). It listens on loopback by default; it only
// parses the requests and writes the replies, the tunnel does the connecting.
package socks5

import (
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"

	"hstun/internal/proto"
)

const (
	repOK              = 0
	repCmdNotSupported = 7
	repAtypNotSupp     = 8

	// CmdConnect and CmdUDPAssociate are the request commands served.
	CmdConnect      = 1
	CmdUDPAssociate = 3
)

// CmdNotSupported is the reply code for a command (or UDP) that is not available.
const CmdNotSupported = repCmdNotSupported

var ErrUnsupported = errors.New("socks5: unsupported request")

// ReadRequest does the greeting and reads one CONNECT request, returning
// "host:port". The caller sets a deadline on c first.
func ReadRequest(c io.ReadWriter) (string, error) {
	cmd, addr, err := ReadCommand(c)
	if err != nil {
		return "", err
	}
	if cmd != CmdConnect {
		_ = WriteReply(c, repCmdNotSupported)
		return "", ErrUnsupported
	}
	return addr, nil
}

// ReadCommand does the greeting and reads one CONNECT or UDP ASSOCIATE request,
// returning the command and "host:port" (for UDP ASSOCIATE the address the client
// says it will send from, often 0.0.0.0:0). Other commands get "command not
// supported". The caller sets a deadline on c first.
func ReadCommand(c io.ReadWriter) (byte, string, error) {
	addr, cmd, err := readCommand(c, nil)
	return cmd, addr, err
}

// Auth is the username and password a client must give (RFC 1929).
type Auth struct{ User, Pass string }

// ErrAuth is returned when the client offers no username/password or gives wrong ones.
var ErrAuth = errors.New("socks5: authentication failed")

// ReadCommandAuth is ReadCommand that requires username/password
// authentication when a is not nil; a client that offers only "no
// authentication" gets "no acceptable methods".
func ReadCommandAuth(c io.ReadWriter, a *Auth) (byte, string, error) {
	addr, cmd, err := readCommand(c, a)
	return cmd, addr, err
}

const (
	methodNone     = 0
	methodPassword = 2
)

// userPass runs the RFC 1929 sub-negotiation after the server chose method 2.
func userPass(c io.ReadWriter, a *Auth) error {
	var h [2]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return err
	}
	if h[0] != 1 {
		return ErrUnsupported
	}
	user := make([]byte, h[1])
	if _, err := io.ReadFull(c, user); err != nil {
		return err
	}
	var pl [1]byte
	if _, err := io.ReadFull(c, pl[:]); err != nil {
		return err
	}
	pass := make([]byte, pl[0])
	if _, err := io.ReadFull(c, pass); err != nil {
		return err
	}
	// both compared in full, so the time does not say which one was wrong
	okU := subtle.ConstantTimeCompare(user, []byte(a.User))
	okP := subtle.ConstantTimeCompare(pass, []byte(a.Pass))
	if okU&okP != 1 {
		_, _ = c.Write([]byte{1, 1})
		return ErrAuth
	}
	_, err := c.Write([]byte{1, 0})
	return err
}

func readCommand(c io.ReadWriter, a *Auth) (string, byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return "", 0, err
	}
	if h[0] != 5 {
		return "", 0, ErrUnsupported
	}
	methods := make([]byte, h[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", 0, err
	}
	want := byte(methodNone)
	if a != nil {
		want = methodPassword
	}
	offered := false
	for _, m := range methods {
		if m == want {
			offered = true
		}
	}
	if !offered {
		_, _ = c.Write([]byte{5, 0xFF})
		if a != nil {
			return "", 0, ErrAuth
		}
		return "", 0, ErrUnsupported
	}
	if _, err := c.Write([]byte{5, want}); err != nil {
		return "", 0, err
	}
	if a != nil {
		if err := userPass(c, a); err != nil {
			return "", 0, err
		}
	}
	var r [4]byte
	if _, err := io.ReadFull(c, r[:]); err != nil {
		return "", 0, err
	}
	if r[0] != 5 {
		return "", 0, ErrUnsupported
	}
	if r[1] != CmdConnect && r[1] != CmdUDPAssociate {
		_ = WriteReply(c, repCmdNotSupported)
		return "", 0, ErrUnsupported
	}
	var host string
	switch r[3] {
	case 1:
		var b [4]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(b[:]).String()
	case 4:
		var b [16]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(b[:]).String()
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return "", 0, err
		}
		if l[0] == 0 {
			_ = WriteReply(c, repAtypNotSupp)
			return "", 0, ErrUnsupported
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(c, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	default:
		_ = WriteReply(c, repAtypNotSupp)
		return "", 0, ErrUnsupported
	}
	var p [2]byte
	if _, err := io.ReadFull(c, p[:]); err != nil {
		return "", 0, err
	}
	port := int(p[0])<<8 | int(p[1])
	if port == 0 && r[1] == CmdConnect {
		return "", 0, ErrUnsupported
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), r[1], nil
}

// WriteReply sends a reply with a zero bind address.
func WriteReply(c io.Writer, rep byte) error {
	_, err := c.Write([]byte{5, rep, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

// OK is the success reply code.
const OK = repOK

// WriteReplyAddr sends a reply with a bind address (UDP ASSOCIATE: the relay).
func WriteReplyAddr(c io.Writer, rep byte, bind netip.AddrPort) error {
	b, err := proto.AppendUDPDest([]byte{5, rep, 0}, proto.UDPDest{IP: bind.Addr(), Port: bind.Port()})
	if err != nil {
		return err
	}
	_, err = c.Write(b)
	return err
}

// ErrFragment is returned for a UDP datagram with FRAG != 0 (not supported: dropped).
var ErrFragment = errors.New("socks5: fragmented udp datagram")

// ParseUDP reads the header of a UDP ASSOCIATE datagram
// (RSV u16 | FRAG u8 | ATYP | DST.ADDR | DST.PORT | DATA) and returns the
// destination and the data, which aliases b.
func ParseUDP(b []byte) (proto.UDPDest, []byte, error) {
	if len(b) < 4 || binary.BigEndian.Uint16(b) != 0 {
		return proto.UDPDest{}, nil, ErrUnsupported
	}
	if b[2] != 0 {
		return proto.UDPDest{}, nil, ErrFragment
	}
	d, n, err := proto.DecodeUDPDest(b[3:])
	if err != nil {
		return proto.UDPDest{}, nil, err
	}
	return d, b[3+n:], nil
}

// AppendUDP appends a UDP ASSOCIATE header for a datagram from src, then data.
func AppendUDP(b []byte, src proto.UDPDest, data []byte) ([]byte, error) {
	b, err := proto.AppendUDPDest(append(b, 0, 0, 0), src)
	if err != nil {
		return nil, err
	}
	return append(b, data...), nil
}
