package exit

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"hstun/internal/config"
	"hstun/internal/proto"
)

func TestSMTPIsRefusedUnlessListed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	open := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x := New(nil, config.SocksExit{Enabled: true}, time.Minute, 16)
	if _, code := x.dialExit(ctx, "127.0.0.1:25"); code != proto.ReplyNotAllowed {
		t.Fatalf("port 25 without allow_ports: reply %d", code)
	}
	if c, code := x.dialExit(ctx, "127.0.0.1:"+open); code != proto.ReplyOK {
		t.Fatalf("an ordinary port was refused: %d", code)
	} else {
		c.Close()
	}
	y := New(nil, config.SocksExit{Enabled: true, AllowPorts: []int{25}}, time.Minute, 16)
	if _, code := y.dialExit(ctx, "127.0.0.1:25"); code == proto.ReplyNotAllowed {
		t.Fatal("port 25 listed in allow_ports was still refused")
	}
}
