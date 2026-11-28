//go:build !linux

package mobile

import (
	"errors"
	"log/slog"

	"hstun/internal/client"
)

// The TUN mode needs a link endpoint for this system (Windows: Wintun, later).
func startTUN(int, *profile, *client.Client, *slog.Logger) (closer, func() map[string]int64, error) {
	return nil, nil, errors.New("the VPN mode is not available on this system yet; use proxy mode")
}
