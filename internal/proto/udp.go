package proto

import (
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

// UDP inside the tunnel (docs/udp-plan.md).
//
// A KindUDP stream carries one UDP association. Its open payload is
//
//	u8 flags | u8 address type | address | u16 port      (the first destination)
//
// and, after the one-byte reply, both directions carry datagram frames:
//
//	u16 length | u8 address type | address | u16 port | payload
//
// length counts everything after itself. From the entry the address is the
// destination, from the exit the source of the reply (the destination as the entry
// named it). Address types are SOCKS5's: 1 IPv4 (4 bytes), 3 a name (u8 length,
// 1..255 bytes), 4 IPv6 (16 bytes).
const (
	KindUDP = 5

	// CapUDP: the exit serves KindUDP streams to any port its policy allows.
	CapUDP = "udp"
	// CapUDPDNS: the exit serves KindUDP streams to port 53 only.
	CapUDPDNS = "udp53"
	// CapRealtime: an entry announces it on a session it opened only for realtime
	// associations (calls). An exit that knows it coalesces its writes on that
	// session (mux.Coalescer); older exits ignore the word.
	CapRealtime = "rt"

	// ProbeUDPEcho is the KindProbe payload of a datagram echo: after the reply
	// byte both directions carry datagram frames and the exit sends every frame
	// back unchanged. An exit before 0.8 answers ReplyFailure (unknown probe).
	ProbeUDPEcho = "udpecho"

	// UDPFlagDNS marks an association that only carries DNS (shorter idle timeout).
	UDPFlagDNS = 1 << 0
	// UDPFlagRealtime marks a call or game association (longer idle timeout).
	UDPFlagRealtime = 1 << 1

	AtypIPv4 = 1
	AtypName = 3
	AtypIPv6 = 4

	// MaxUDPFrame caps the length field of a datagram frame (u16).
	MaxUDPFrame = 0xFFFF
)

var ErrBadUDP = errors.New("bad udp frame")

// UDPDest is a datagram address: an IP or a name, and a port.
type UDPDest struct {
	IP   netip.Addr // valid unless Name is set
	Name string
	Port uint16
}

// String is "ip:port" or "name:port".
func (d UDPDest) String() string {
	if d.Name != "" {
		return d.Name + ":" + strconv.Itoa(int(d.Port))
	}
	return netip.AddrPortFrom(d.IP, d.Port).String()
}

// ParseUDPDest parses "host:port" (an IP literal or a name).
func ParseUDPDest(hostport string) (UDPDest, error) {
	i := strings.LastIndexByte(hostport, ':')
	if i < 0 {
		return UDPDest{}, ErrBadUDP
	}
	host := strings.TrimSuffix(strings.TrimPrefix(hostport[:i], "["), "]")
	p, err := strconv.Atoi(hostport[i+1:])
	if err != nil || p < 0 || p > 65535 {
		return UDPDest{}, ErrBadUDP
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return UDPDest{IP: ip.Unmap(), Port: uint16(p)}, nil
	}
	if host == "" || len(host) > 255 {
		return UDPDest{}, ErrBadUDP
	}
	return UDPDest{Name: host, Port: uint16(p)}, nil
}

// AppendUDPDest appends the address type, address and port.
func AppendUDPDest(b []byte, d UDPDest) ([]byte, error) {
	switch {
	case d.Name != "":
		if len(d.Name) > 255 {
			return nil, ErrBadUDP
		}
		b = append(b, AtypName, byte(len(d.Name)))
		b = append(b, d.Name...)
	case d.IP.Is4() || d.IP.Is4In6():
		a := d.IP.Unmap().As4()
		b = append(b, AtypIPv4)
		b = append(b, a[:]...)
	case d.IP.Is6():
		a := d.IP.As16()
		b = append(b, AtypIPv6)
		b = append(b, a[:]...)
	default:
		return nil, ErrBadUDP
	}
	return binary.BigEndian.AppendUint16(b, d.Port), nil
}

// DecodeUDPDest reads an address from the start of b and returns it with the
// number of bytes it used.
func DecodeUDPDest(b []byte) (UDPDest, int, error) {
	if len(b) < 1 {
		return UDPDest{}, 0, ErrBadUDP
	}
	var d UDPDest
	n := 1
	switch b[0] {
	case AtypIPv4:
		if len(b) < 1+4+2 {
			return UDPDest{}, 0, ErrBadUDP
		}
		d.IP = netip.AddrFrom4([4]byte(b[1:5]))
		n += 4
	case AtypIPv6:
		if len(b) < 1+16+2 {
			return UDPDest{}, 0, ErrBadUDP
		}
		d.IP = netip.AddrFrom16([16]byte(b[1:17])).Unmap()
		n += 16
	case AtypName:
		if len(b) < 2 {
			return UDPDest{}, 0, ErrBadUDP
		}
		l := int(b[1])
		if l == 0 || len(b) < 2+l+2 {
			return UDPDest{}, 0, ErrBadUDP
		}
		d.Name = string(b[2 : 2+l])
		n += 1 + l
	default:
		return UDPDest{}, 0, ErrBadUDP
	}
	d.Port = binary.BigEndian.Uint16(b[n : n+2])
	return d, n + 2, nil
}

// UDPOpenPayload builds the open payload of a KindUDP stream.
func UDPOpenPayload(flags byte, first UDPDest) (string, error) {
	b, err := AppendUDPDest([]byte{flags}, first)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ParseUDPOpen reads the open payload of a KindUDP stream.
func ParseUDPOpen(p string) (flags byte, first UDPDest, err error) {
	if len(p) < 2 {
		return 0, UDPDest{}, ErrBadUDP
	}
	d, n, err := DecodeUDPDest([]byte(p[1:]))
	if err != nil || 1+n != len(p) {
		return 0, UDPDest{}, ErrBadUDP
	}
	return p[0], d, nil
}

// AppendUDPFrame appends one datagram frame.
func AppendUDPFrame(b []byte, d UDPDest, payload []byte) ([]byte, error) {
	start := len(b)
	b = append(b, 0, 0)
	b, err := AppendUDPDest(b, d)
	if err != nil {
		return nil, err
	}
	b = append(b, payload...)
	n := len(b) - start - 2
	if n > MaxUDPFrame {
		return nil, ErrTooLong
	}
	binary.BigEndian.PutUint16(b[start:], uint16(n))
	return b, nil
}

// ParseUDPFrameBody parses the part of a frame after its length field.
func ParseUDPFrameBody(body []byte) (UDPDest, []byte, error) {
	d, n, err := DecodeUDPDest(body)
	if err != nil {
		return UDPDest{}, nil, err
	}
	return d, body[n:], nil
}

// ReadUDPFrame reads one frame into buf (which must hold MaxUDPFrame bytes) and
// returns the address and the payload, which aliases buf.
func ReadUDPFrame(r io.Reader, buf []byte) (UDPDest, []byte, error) {
	var l [2]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		return UDPDest{}, nil, err
	}
	n := int(binary.BigEndian.Uint16(l[:]))
	if n > len(buf) {
		return UDPDest{}, nil, ErrTooLong
	}
	if _, err := io.ReadFull(r, buf[:n]); err != nil {
		return UDPDest{}, nil, err
	}
	return ParseUDPFrameBody(buf[:n])
}

// HasCap reports whether a capability announcement (space-separated words) lists c.
func HasCap(payload, c string) bool {
	for _, w := range strings.Fields(payload) {
		if w == c {
			return true
		}
	}
	return false
}

// UDP levels an exit can announce.
const (
	UDPNone = 0 // no UDP streams (older exit, or udp = "off")
	UDPDNS  = 1 // port 53 only
	UDPAll  = 2 // every port its policy allows
)

// UDPLevel reads the UDP level out of a capability announcement.
func UDPLevel(payload string) int {
	switch {
	case HasCap(payload, CapUDP):
		return UDPAll
	case HasCap(payload, CapUDPDNS):
		return UDPDNS
	}
	return UDPNone
}
