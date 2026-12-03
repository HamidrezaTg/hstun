//go:build !linux && !windows

package edgecheck

func defaultRoute() (iface, gw string) { return "", "" }
