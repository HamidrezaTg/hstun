package tun

import (
	"context"
	"sync"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

// Device is a TUN device that is not a file descriptor: the subset of
// golang.zx2c4.com/wireguard/tun.Device the stack needs (Windows: a Wintun
// adapter). Read and Write move IP packets (no ethernet header) starting at
// offset in each buffer.
type Device interface {
	Read(bufs [][]byte, sizes []int, offset int) (n int, err error)
	Write(bufs [][]byte, offset int) (int, error)
	BatchSize() int
	Close() error
}

// DeviceStack is a Stack on a Device; Close also closes the device.
type DeviceStack struct {
	*Stack
	dev    Device
	ep     *channel.Endpoint
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// NewWithDevice starts a stack on dev: one goroutine reads packets from the
// device into the stack, one writes the stack's packets to the device.
func NewWithDevice(dev Device, cfg Config) (*DeviceStack, error) {
	if cfg.MTU == 0 {
		cfg.MTU = 1500
	}
	ep := channel.New(512, cfg.MTU, "")
	st, err := NewWithEndpoint(ep, cfg)
	if err != nil {
		ep.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &DeviceStack{Stack: st, dev: dev, ep: ep, cancel: cancel}
	d.wg.Add(2)
	go d.inbound(int(cfg.MTU))
	go d.outbound(ctx)
	return d, nil
}

// inbound moves packets from the device into the stack until the device fails or closes.
func (d *DeviceStack) inbound(mtu int) {
	defer d.wg.Done()
	n := max(d.dev.BatchSize(), 1)
	const offset = 0
	bufs := make([][]byte, n)
	for i := range bufs {
		bufs[i] = make([]byte, offset+mtu+64)
	}
	sizes := make([]int, n)
	for {
		got, err := d.dev.Read(bufs, sizes, offset)
		for i := 0; i < got; i++ {
			d.inject(bufs[i][offset : offset+sizes[i]])
		}
		if err != nil {
			return
		}
	}
}

func (d *DeviceStack) inject(pkt []byte) {
	if len(pkt) == 0 {
		return
	}
	var proto = ipv4.ProtocolNumber
	switch header.IPVersion(pkt) {
	case header.IPv4Version:
	case header.IPv6Version:
		proto = ipv6.ProtocolNumber
	default:
		return
	}
	pb := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), pkt...))})
	d.ep.InjectInbound(proto, pb)
	pb.DecRef()
}

// outbound writes the stack's packets to the device.
func (d *DeviceStack) outbound(ctx context.Context) {
	defer d.wg.Done()
	for {
		pb := d.ep.ReadContext(ctx)
		if pb == nil {
			return
		}
		v := pb.ToView()
		pb.DecRef()
		_, err := d.dev.Write([][]byte{v.AsSlice()}, 0)
		v.Release()
		if err != nil && ctx.Err() != nil {
			return
		}
	}
}

// Close stops the stack and closes the device.
func (d *DeviceStack) Close() {
	d.once.Do(func() {
		d.cancel()
		_ = d.dev.Close() // unblocks inbound's Read
		d.Stack.Close()
		d.ep.Close()
		d.wg.Wait()
	})
}
