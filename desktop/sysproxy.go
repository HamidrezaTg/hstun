package desktop

import (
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
	one, ov := uint32(1), proxyOverride
	// a PAC script would win over ProxyServer, so it is off while PTunnel's proxy is on
	if err := st.write(proxyValues{ProxyEnable: &one, ProxyServer: &server, ProxyOverride: &ov}); err != nil {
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
