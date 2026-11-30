package desktop

import (
	"errors"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	internetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	connections      = internetSettings + `\Connections`
	connBlob         = "DefaultConnectionSettings"
)

var (
	wininet           = windows.NewLazySystemDLL("wininet.dll")
	internetSetOption = wininet.NewProc("InternetSetOptionW")
)

const (
	internetOptionRefresh         = 37
	internetOptionSettingsChanged = 39
)

type regStore struct{}

func sysStore() proxyStore { return regStore{} }

func (regStore) read() (proxyValues, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE)
	if err != nil {
		return proxyValues{}, err
	}
	defer k.Close()
	var v proxyValues
	if n, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		x := uint32(n)
		v.ProxyEnable = &x
	}
	str := func(name string) *string {
		s, _, err := k.GetStringValue(name)
		if err != nil {
			return nil
		}
		return &s
	}
	v.ProxyServer, v.ProxyOverride, v.AutoConfigURL = str("ProxyServer"), str("ProxyOverride"), str("AutoConfigURL")
	if b, err := readBlob(); err == nil {
		if on, ok := blobAutoDetect(b); ok {
			v.AutoDetect = &on
		}
	}
	return v, nil
}

func readBlob() ([]byte, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, connections, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(connBlob)
	return b, err
}

// writeAutoDetect sets the WPAD flag in DefaultConnectionSettings; no blob = nothing to change.
func writeAutoDetect(on bool) error {
	b, err := readBlob()
	if err != nil {
		return nil
	}
	nb := setBlobAutoDetect(b, on)
	if nb == nil {
		return nil
	}
	if cur, _ := blobAutoDetect(b); cur == on {
		return nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, connections, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetBinaryValue(connBlob, nb)
}

func (regStore) write(v proxyValues) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	del := func(name string) error {
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	if v.ProxyEnable != nil {
		if err := k.SetDWordValue("ProxyEnable", *v.ProxyEnable); err != nil {
			return err
		}
	} else if err := k.SetDWordValue("ProxyEnable", 0); err != nil {
		return err
	}
	for name, s := range map[string]*string{"ProxyServer": v.ProxyServer, "ProxyOverride": v.ProxyOverride, "AutoConfigURL": v.AutoConfigURL} {
		if s == nil {
			if err := del(name); err != nil {
				return err
			}
		} else if err := k.SetStringValue(name, *s); err != nil {
			return err
		}
	}
	if v.AutoDetect != nil {
		return writeAutoDetect(*v.AutoDetect)
	}
	return nil
}

func (regStore) refresh() {
	if internetSetOption.Find() != nil {
		return
	}
	internetSetOption.Call(0, internetOptionSettingsChanged, 0, 0)
	internetSetOption.Call(0, internetOptionRefresh, 0, 0)
}
