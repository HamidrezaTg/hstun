//go:build !windows

package desktop

import "errors"

func startVPN(string, string) error {
	return errors.New("the VPN mode of the desktop app is only on Windows; use proxy mode")
}
