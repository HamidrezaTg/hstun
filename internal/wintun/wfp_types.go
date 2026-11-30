//go:build amd64 || arm64

package wintun

// The Windows Filtering Platform structures (fwptypes.h, fwpmtypes.h) as the
// 64-bit Windows ABI lays them out. They build on every 64-bit target so
// wfp_types_test.go can check the layout on Linux too; only wfp_windows.go
// uses them. Pointers to memory Go does not own (WFP's app ID blob) or that
// must not move are uintptr, kept alive by the caller.

type wfpGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type fwpByteBlob struct {
	size uint32
	data *uint8
}

// fwpValue0 is FWP_VALUE0 and FWP_CONDITION_VALUE0: a type and a union that
// holds UINT8/16/32 in place and everything else as a pointer.
type fwpValue0 struct {
	typ   uint32
	value uintptr
}

type fwpmDisplayData0 struct {
	name        *uint16
	description *uint16
}

type fwpmFilterCondition0 struct {
	fieldKey  wfpGUID
	matchType uint32
	value     fwpValue0
}

type fwpmAction0 struct {
	typ        uint32
	filterType wfpGUID
}

type fwpmFilter0 struct {
	filterKey           wfpGUID
	displayData         fwpmDisplayData0
	flags               uint32
	providerKey         *wfpGUID
	providerData        fwpByteBlob
	layerKey            wfpGUID
	subLayerKey         wfpGUID
	weight              fwpValue0
	numFilterConditions uint32
	filterCondition     *fwpmFilterCondition0
	action              fwpmAction0
	providerContextKey  [2]uint64 // union { UINT64 rawContext; GUID providerContextKey; }: 8-aligned
	reserved            *wfpGUID
	filterID            uint64
	effectiveWeight     fwpValue0
}

type fwpmSession0 struct {
	sessionKey           wfpGUID
	displayData          fwpmDisplayData0
	flags                uint32
	txnWaitTimeoutInMSec uint32
	processID            uint32
	sid                  uintptr
	username             *uint16
	kernelMode           int32
}

type fwpmSublayer0 struct {
	subLayerKey  wfpGUID
	displayData  fwpmDisplayData0
	flags        uint32
	providerKey  *wfpGUID
	providerData fwpByteBlob
	weight       uint16
}

// Values from fwptypes.h / fwpmu.h (cross-checked with WireGuard for Windows' firewall package).
const (
	fwpUint8        = 1
	fwpUint16       = 2
	fwpUint32       = 3
	fwpUint64       = 4
	fwpByteBlobType = 12

	fwpMatchEqual       = 0
	fwpMatchFlagsAllSet = 6

	fwpActionBlock  = 0x1001
	fwpActionPermit = 0x1002

	fwpConditionFlagIsLoopback = 0x1
	fwpmSessionFlagDynamic     = 0x1
	rpcCAuthnWinNT             = 10
)

var (
	layerALEAuthConnectV4 = wfpGUID{0xc38d57d1, 0x05a7, 0x4c33, [8]byte{0x90, 0x4f, 0x7f, 0xbc, 0xee, 0xe6, 0x0e, 0x82}}
	layerALEAuthConnectV6 = wfpGUID{0x4a72393b, 0x319f, 0x44bc, [8]byte{0x84, 0xc3, 0xba, 0x54, 0xdc, 0xb3, 0xb6, 0xb4}}

	condIPLocalInterface = wfpGUID{0x4cd62a49, 0x59c3, 0x4969, [8]byte{0xb7, 0xf3, 0xbd, 0xa5, 0xd3, 0x28, 0x90, 0xa4}}
	condIPRemotePort     = wfpGUID{0xc35a604d, 0xd22b, 0x4e1a, [8]byte{0x91, 0xb4, 0x68, 0xf6, 0x74, 0xee, 0x67, 0x4b}}
	condIPProtocol       = wfpGUID{0x3971ef2b, 0x623e, 0x4f9a, [8]byte{0x8c, 0xb1, 0x6e, 0x79, 0xb8, 0x06, 0xb9, 0xa7}}
	condALEAppID         = wfpGUID{0xd78e1e87, 0x8644, 0x4ea5, [8]byte{0x94, 0x37, 0xd8, 0x09, 0xec, 0xef, 0xc9, 0x71}}
	condFlags            = wfpGUID{0x632ce23b, 0x5167, 0x435c, [8]byte{0x86, 0xd7, 0xe9, 0x03, 0x68, 0x4a, 0xa8, 0x0c}}
)

// dnsPorts are blocked outside the tunnel: DNS (UDP and TCP 53) and DNS over TLS (853).
var dnsPorts = []uint16{53, 853}
