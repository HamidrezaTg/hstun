package mobile

import (
	"log/slog"

	"hstun/internal/tun"
)

func startTUN(fd int, p *profile, up upstream, log *slog.Logger, prot Protector) (closer, func() map[string]int64, error) {
	cfg := tunConfig(p, up, log, prot)
	cfg.FD = fd
	st, err := tun.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	return st, tunStats(st), nil
}
