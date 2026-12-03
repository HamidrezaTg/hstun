//go:build !linux && !windows

package desktop

func defaultGateway() string { return "" }
