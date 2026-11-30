package desktop

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// The Windows system proxy (WinINET, per user: HKCU\Software\Microsoft\Windows\
// CurrentVersion\Internet Settings). Browsers that follow it (Edge, Chrome,
// and Firefox with "use system proxy settings") then go through the tunnel.
// The values from before are saved to a file first, so Disconnect, and the
// next start after a crash, put them back.

// proxyValues are the Internet Settings values PTunnel changes; nil = the value was not there.
type proxyValues struct {
	ProxyEnable   *uint32 `json:"ProxyEnable"`
	ProxyServer   *string `json:"ProxyServer"`
	ProxyOverride *string `json:"ProxyOverride"`
	AutoConfigURL *string `json:"AutoConfigURL"`
	// AutoDetect is "Automatically detect settings" (WPAD), a flag in the
	// Connections\DefaultConnectionSettings blob; nil = no blob (left alone).
	// WinINET tries WPAD before the manual proxy, so a network that serves a
	// PAC file (DHCP option 252, a wpad.<domain> name) would take browsers
	// around PTunnel: it is off while PTunnel's proxy is on.
	AutoDetect *bool `json:"AutoDetect,omitempty"`
}

// The DefaultConnectionSettings blob: u32 version, u32 change counter, u32
// flags (PROXY_TYPE_DIRECT 1, PROXY_TYPE_PROXY 2, PROXY_TYPE_AUTO_PROXY_URL 4,
// PROXY_TYPE_AUTO_DETECT 8), then the strings, all little-endian.
const (
	blobFlagsOff     = 8
	proxyTypeAutoDet = 8
)

// blobAutoDetect reads the auto-detect flag; ok is false for a blob too short to have flags.
func blobAutoDetect(b []byte) (on, ok bool) {
	if len(b) < blobFlagsOff+4 {
		return false, false
	}
	return binary.LittleEndian.Uint32(b[blobFlagsOff:])&proxyTypeAutoDet != 0, true
}

// setBlobAutoDetect returns a copy of b with the auto-detect flag set to on and
// the change counter moved on, or nil when b has no flags.
func setBlobAutoDetect(b []byte, on bool) []byte {
	if len(b) < blobFlagsOff+4 {
		return nil
	}
	out := append([]byte(nil), b...)
	f := binary.LittleEndian.Uint32(out[blobFlagsOff:])
	if on {
		f |= proxyTypeAutoDet
	} else {
		f &^= proxyTypeAutoDet
	}
	binary.LittleEndian.PutUint32(out[blobFlagsOff:], f)
	binary.LittleEndian.PutUint32(out[4:], binary.LittleEndian.Uint32(out[4:])+1)
	return out
}

// proxyStore reads and writes those values (the registry on Windows; a fake in tests).
type proxyStore interface {
	read() (proxyValues, error)
	write(proxyValues) error // nil fields are deleted
	refresh()                // tell WinINET (and the browsers) the settings changed
}

// backupPath is where the values from before wait; its existence means "PTunnel set the proxy".
var backupPath = func() (string, error) {
	d, err := os.UserConfigDir() // %APPDATA% on Windows
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "PTunnel", "sysproxy-backup.json"), nil
}

// ProxyServerValue is how WinINET's ProxyServer names per-scheme proxies.
func ProxyServerValue(httpAddr, socksAddr string) string {
	v := ""
	if httpAddr != "" {
		v = "http=" + httpAddr + ";https=" + httpAddr
	}
	if socksAddr != "" {
		if v != "" {
			v += ";"
		}
		v += "socks=" + socksAddr
	}
	return v
}

const proxyOverride = "<local>;localhost;127.*;[::1]"

func setSysProxy(st proxyStore, httpAddr, socksAddr string) error {
	server := ProxyServerValue(httpAddr, socksAddr)
	if server == "" {
		return errors.New("system proxy: no address")
	}
	p, err := backupPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err != nil { // keep the oldest backup: that one is the user's own setting
		old, err := st.read()
		if err != nil {
			return err
		}
		b, _ := json.Marshal(old)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return err
		}
	}
	one, ov, off := uint32(1), proxyOverride, false
	// a PAC script, set (AutoConfigURL) or found on the network (WPAD), would win
	// over ProxyServer, so both are off while PTunnel's proxy is on
	if err := st.write(proxyValues{ProxyEnable: &one, ProxyServer: &server, ProxyOverride: &ov, AutoDetect: &off}); err != nil {
		return err
	}
	st.refresh()
	return nil
}

func restoreSysProxy(st proxyStore) error {
	p, err := backupPath()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil // nothing of ours to undo
	}
	if err != nil {
		return err
	}
	var old proxyValues
	if err := json.Unmarshal(b, &old); err != nil {
		// unreadable backup: switch the proxy off rather than leave browsers on a dead port
		zero := uint32(0)
		old = proxyValues{ProxyEnable: &zero}
	}
	if err := st.write(old); err != nil {
		return err
	}
	st.refresh()
	return os.Remove(p)
}

func sysProxyActive() bool {
	p, err := backupPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// SysProxySet points the Windows system proxy at the local proxies
// (httpAddr for http and https, socksAddr as socks; either may be empty).
// Returns "" or the error.
func SysProxySet(httpAddr, socksAddr string) string {
	return errStr(setSysProxy(sysStore(), httpAddr, socksAddr))
}

// SysProxyRestore puts back the settings from before SysProxySet, if PTunnel
// changed them (also after a crash: the app calls it when it starts).
func SysProxyRestore() string { return errStr(restoreSysProxy(sysStore())) }

// SysProxyActive reports whether PTunnel's system proxy setting is in place.
func SysProxyActive() bool { return sysProxyActive() }

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
