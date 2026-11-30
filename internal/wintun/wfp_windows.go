//go:build windows && (amd64 || arm64)

package wintun

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DNS leak block (audit F3-01). Windows resolves names on every interface that
// has a DNS server ("smart multi-homed name resolution"), so with only the
// adapter's routes and DNS the physical adapter's resolver (usually the home
// router, on-link and so past 0.0.0.0/1) still gets the queries in clear.
// While connected, Windows Filtering Platform filters in a dynamic session
// block outbound DNS (UDP/TCP 53) and DNS over TLS (853) on every interface
// except the Wintun adapter and loopback, and except this program's own
// sockets (the tunnel's bootstrap resolvers, which must reach the network).
// A dynamic session's filters go away when its handle closes: on Close, and
// also when the process ends or crashes, so nothing is left behind.

var (
	fwpuclnt                      = windows.NewLazySystemDLL("fwpuclnt.dll")
	procFwpmEngineOpen0           = fwpuclnt.NewProc("FwpmEngineOpen0")
	procFwpmEngineClose0          = fwpuclnt.NewProc("FwpmEngineClose0")
	procFwpmTransactionBegin0     = fwpuclnt.NewProc("FwpmTransactionBegin0")
	procFwpmTransactionCommit0    = fwpuclnt.NewProc("FwpmTransactionCommit0")
	procFwpmTransactionAbort0     = fwpuclnt.NewProc("FwpmTransactionAbort0")
	procFwpmSubLayerAdd0          = fwpuclnt.NewProc("FwpmSubLayerAdd0")
	procFwpmFilterAdd0            = fwpuclnt.NewProc("FwpmFilterAdd0")
	procFwpmGetAppIdFromFileName0 = fwpuclnt.NewProc("FwpmGetAppIdFromFileName0")
	procFwpmFreeMemory0           = fwpuclnt.NewProc("FwpmFreeMemory0")
)

func wfpErr(op string, r uintptr) error {
	if r == 0 {
		return nil
	}
	return fmt.Errorf("wfp %s: %w", op, windows.Errno(r))
}

// dnsBlock is an open WFP engine handle with a dynamic session holding the filters.
type dnsBlock struct{ engine windows.Handle }

func (b *dnsBlock) Close() error {
	if b == nil || b.engine == 0 {
		return nil
	}
	r, _, _ := procFwpmEngineClose0.Call(uintptr(b.engine))
	b.engine = 0
	return wfpErr("close", r)
}

func newGUID() (wfpGUID, error) {
	g, err := windows.GenerateGUID()
	if err != nil {
		return wfpGUID{}, err
	}
	return wfpGUID{g.Data1, g.Data2, g.Data3, g.Data4}, nil
}

// blockDNSOutside adds the filters for the adapter with interface LUID luid.
func blockDNSOutside(luid uint64) (*dnsBlock, error) {
	if err := procFwpmEngineOpen0.Find(); err != nil {
		return nil, fmt.Errorf("wfp: %w", err)
	}
	name, _ := windows.UTF16PtrFromString("PTunnel DNS leak block")
	session := fwpmSession0{
		displayData:          fwpmDisplayData0{name: name},
		flags:                fwpmSessionFlagDynamic,
		txnWaitTimeoutInMSec: windows.INFINITE,
	}
	var engine windows.Handle
	r, _, _ := procFwpmEngineOpen0.Call(0, rpcCAuthnWinNT, 0, uintptr(unsafe.Pointer(&session)), uintptr(unsafe.Pointer(&engine)))
	runtime.KeepAlive(&session)
	if err := wfpErr("engine open", r); err != nil {
		return nil, err
	}
	b := &dnsBlock{engine: engine}
	if err := b.add(luid, name); err != nil {
		_ = b.Close()
		return nil, err
	}
	return b, nil
}

func (b *dnsBlock) add(luid uint64, name *uint16) (err error) {
	h := uintptr(b.engine)
	if r, _, _ := procFwpmTransactionBegin0.Call(h, 0); r != 0 {
		return wfpErr("transaction", r)
	}
	defer func() {
		if err != nil {
			procFwpmTransactionAbort0.Call(h)
			return
		}
		if r, _, _ := procFwpmTransactionCommit0.Call(h); r != 0 {
			err = wfpErr("commit", r)
		}
	}()
	subKey, err := newGUID()
	if err != nil {
		return err
	}
	sub := fwpmSublayer0{subLayerKey: subKey, displayData: fwpmDisplayData0{name: name}, weight: 0xffff}
	r, _, _ := procFwpmSubLayerAdd0.Call(h, uintptr(unsafe.Pointer(&sub)), 0)
	runtime.KeepAlive(&sub)
	if err := wfpErr("sublayer", r); err != nil {
		return err
	}

	// this program's own sockets (the bootstrap resolvers) stay allowed
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe16, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var appID *fwpByteBlob
	r, _, _ = procFwpmGetAppIdFromFileName0.Call(uintptr(unsafe.Pointer(exe16)), uintptr(unsafe.Pointer(&appID)))
	if err := wfpErr("app id", r); err != nil {
		return err
	}
	defer procFwpmFreeMemory0.Call(uintptr(unsafe.Pointer(&appID)))

	luidCopy := new(uint64)
	*luidCopy = luid
	add := func(layer wfpGUID, weight uint8, action uint32, conds []fwpmFilterCondition0) error {
		f := fwpmFilter0{
			displayData:         fwpmDisplayData0{name: name},
			layerKey:            layer,
			subLayerKey:         subKey,
			weight:              fwpValue0{typ: fwpUint8, value: uintptr(weight)},
			numFilterConditions: uint32(len(conds)),
			action:              fwpmAction0{typ: action},
		}
		if len(conds) > 0 {
			f.filterCondition = &conds[0]
		}
		var id uint64
		r, _, _ := procFwpmFilterAdd0.Call(h, uintptr(unsafe.Pointer(&f)), 0, uintptr(unsafe.Pointer(&id)))
		runtime.KeepAlive(&f)
		runtime.KeepAlive(conds)
		runtime.KeepAlive(luidCopy)
		runtime.KeepAlive(appID)
		return wfpErr("filter", r)
	}
	for _, layer := range []wfpGUID{layerALEAuthConnectV4, layerALEAuthConnectV6} {
		// weights: within the sublayer the heaviest matching filter decides
		if err := add(layer, 15, fwpActionPermit, []fwpmFilterCondition0{
			{fieldKey: condFlags, matchType: fwpMatchFlagsAllSet, value: fwpValue0{typ: fwpUint32, value: fwpConditionFlagIsLoopback}},
		}); err != nil {
			return fmt.Errorf("%w (permit loopback)", err)
		}
		if err := add(layer, 14, fwpActionPermit, []fwpmFilterCondition0{
			{fieldKey: condIPLocalInterface, matchType: fwpMatchEqual, value: fwpValue0{typ: fwpUint64, value: uintptr(unsafe.Pointer(luidCopy))}},
		}); err != nil {
			return fmt.Errorf("%w (permit the adapter)", err)
		}
		if err := add(layer, 13, fwpActionPermit, []fwpmFilterCondition0{
			{fieldKey: condALEAppID, matchType: fwpMatchEqual, value: fwpValue0{typ: fwpByteBlobType, value: uintptr(unsafe.Pointer(appID))}},
		}); err != nil {
			return fmt.Errorf("%w (permit this program)", err)
		}
		for _, port := range dnsPorts {
			// conditions with the same field are ORed, different fields ANDed: (TCP or UDP) and port
			if err := add(layer, 10, fwpActionBlock, []fwpmFilterCondition0{
				{fieldKey: condIPProtocol, matchType: fwpMatchEqual, value: fwpValue0{typ: fwpUint8, value: windows.IPPROTO_TCP}},
				{fieldKey: condIPProtocol, matchType: fwpMatchEqual, value: fwpValue0{typ: fwpUint8, value: windows.IPPROTO_UDP}},
				{fieldKey: condIPRemotePort, matchType: fwpMatchEqual, value: fwpValue0{typ: fwpUint16, value: uintptr(port)}},
			}); err != nil {
				return fmt.Errorf("%w (block port %d)", err, port)
			}
		}
	}
	return nil
}

var errNoLUID = errors.New("wintun: the adapter has no LUID")
