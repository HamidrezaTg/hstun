package mobile

import (
	"log/slog"

	"hstun/internal/client"
	"hstun/internal/tun"
)

func startTUN(fd int, p *profile, c *client.Client, log *slog.Logger) (closer, func() map[string]int64, error) {
	cfg := tunConfig(p, c, log)
	cfg.FD = fd
	st, err := tun.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	return st, tunStats(st), nil
}
