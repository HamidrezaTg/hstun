//go:build !linux

package mobile

import (
	"errors"
	"log/slog"
)

// The TUN mode needs a link endpoint for this system (Windows: Wintun, later).
func startTUN(int, *profile, upstream, *slog.Logger, Protector) (closer, func() map[string]int64, error) {
	return nil, nil, errors.New("the VPN mode is not available on this system yet; use proxy mode")
}
