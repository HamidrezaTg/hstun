// Package wintun is the Windows side of the VPN mode: a Wintun adapter
// (golang.zx2c4.com/wireguard/tun, which loads wintun.dll), its address,
// routes and DNS, and the socket option that keeps the tunnel's own
// connections on the physical interface. It needs administrator rights and
// builds only on Windows; it is the least tested part of the desktop app.
package wintun
